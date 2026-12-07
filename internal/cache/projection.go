package cache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"

	"github.com/ydnikolaev/a2ahub/internal/space"
)

// This file is the disk half of the read model: a disposable projection of
// buildIndex's OUTPUT under the Store's cache dir, so a read verb on an
// unchanged mirror skips the walk, the parse, the fold and the `git log`
// (devkit-asks-2026-11 P2). It is a pure function of (mirror HEAD, own system,
// manifest, working-tree fingerprint, binary, layout) and nothing in it is authoritative: deleting the
// file only costs one rebuild (D-001).
//
// Three rules carry the design, and each exists because the cheaper shape is
// a false answer:
//
//   - A projection that cannot be READ is never an empty answer. Absent,
//     truncated, garbage, another key, another codec: every one is a rebuild
//     followed by an overwrite (anti-pattern 22 — a file that could not be
//     judged is not a file that said "nothing open").
//   - A projection that cannot be WRITTEN is not an error either: the answer
//     comes from the fresh build the caller already holds.
//   - Nothing time-derived is stored. The expired overlay, stale SLA, overdue
//     and sync age are computed by the readers from their own clock AFTER the
//     read, exactly as with a fresh build.

// projectionCodecVersion is bumped whenever the persisted layout changes or
// whenever a field of foldedArtifact (or anything reachable from it) is added
// or removed. projection_golden_test.go refuses a graph change that does not
// come with a bump, because the codec would otherwise carry the old fields and
// silently zero the new one on every warm read.
const projectionCodecVersion = 2

// projectionMaxBytes bounds the read of one projection file. It is NOT
// maxCacheReadBytes: a projection carries every artifact's raw body, and a
// real space is several MiB, so the 1 MiB mirror-file bound would reject every
// warm read and quietly turn the feature off. Exceeding it is a read failure
// (rebuild), never a truncated answer.
const projectionMaxBytes = 256 << 20

// projector is the Store's disk layer. A zero dir or identity disables it: the
// entry point then answers straight from buildIndex.
type projector struct {
	// dir is <cacheDir>/index. Empty when the Store has no cache dir (the
	// doctor's cache-less Store, a test double).
	dir string
	// identity names this build of the binary; a different build never trusts
	// another build's projection. Empty means it could not be determined, which
	// disables the layer rather than trusting every build.
	identity string
	// git runs one git command in a mirror. A seam so a test can count the
	// `git log` a warm read must not spawn.
	git func(ctx context.Context, dir string, args ...string) (string, error)
}

func newProjector(cacheDir string) *projector {
	p := &projector{identity: processBuildIdentity(), git: runGitOutput}
	if cacheDir != "" {
		p.dir = projectionIndexDir(cacheDir)
	}
	return p
}

func (p *projector) enabled() bool { return p != nil && p.dir != "" && p.identity != "" }

var (
	buildIdentityOnce sync.Once
	buildIdentityVal  string
)

// processBuildIdentity is this process's binary identity: the Go toolchain,
// the main module version, the VCS revision and dirty flag when the build
// embedded them, and the executable's size and mtime. The last part is the one
// that always moves: a local build's module version is "(devel)" and a build
// from an uncommitted tree shares its revision with the one before it (and
// `-buildvcs=false` drops the VCS facts altogether), so only the file itself
// tells two builds apart cheaply. Empty when it cannot be established.
func processBuildIdentity() string {
	buildIdentityOnce.Do(func() {
		exe, err := os.Executable()
		if err != nil {
			return
		}
		fi, err := os.Stat(exe)
		if err != nil {
			return
		}
		var b strings.Builder
		if bi, ok := debug.ReadBuildInfo(); ok {
			b.WriteString(bi.GoVersion + "|" + bi.Main.Path + "@" + bi.Main.Version)
			for _, s := range bi.Settings {
				if s.Key == "vcs.revision" || s.Key == "vcs.modified" {
					b.WriteString("|" + s.Key + "=" + s.Value)
				}
			}
		}
		b.WriteString("|exe=" + strconv.FormatInt(fi.Size(), 10) + ":" + strconv.FormatInt(fi.ModTime().UnixNano(), 10))
		buildIdentityVal = b.String()
	})
	return buildIdentityVal
}

// manifestDigest is the sha256 of the manifest's own deterministic encoding.
// ok is false when the manifest cannot be encoded (a structured `gates` value
// with non-string keys): a manifest that cannot be keyed is never cached.
func manifestDigest(m space.Manifest) (string, bool) {
	raw, err := json.Marshal(m)
	if err != nil {
		return "", false
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), true
}

// projectionKey is everything a stored projection is valid under besides the
// layout (codec version and field fingerprint), which the file header carries
// and the reader checks before it trusts anything else.
type projectionKey struct {
	Head      string
	OwnSystem string
	Manifest  string
	Identity  string
	// Tree fingerprints the mirror's working tree (treeFingerprint). buildIndex
	// reads FILES, not commits, so a mirror whose files differ from HEAD (a
	// funnel write in flight, a hand edit, a fixture that seeds files without
	// committing) is a different input than the same HEAD clean — and must
	// not be answered from the clean one's projection.
	Tree string
}

// sameContext reports whether two keys differ at most in Head and Tree: the
// only cases where the stored commit order is a prefix of (or equal to) the
// current one.
func (k projectionKey) sameContext(o projectionKey) bool {
	k.Head, o.Head = "", ""
	k.Tree, o.Tree = "", ""
	return k == o
}

// orderState is the commit-order half of a projection: the first-parent
// history up to head as buildIndex consumes it (path -> first commit index),
// plus how many commits it covered, so an extension continues the numbering.
type orderState struct {
	head  string
	count int64
	seq   map[string]int64
}

var safeSpaceFile = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

// projectionFileName is the one naming rule of a space's projection file: the
// id itself when it is a plain file name, its hash otherwise, so no id can
// escape the index directory. projectionPath and RemoveSpaceProjection both
// resolve through it.
func projectionFileName(spaceID string) string {
	name := spaceID
	if !safeSpaceFile.MatchString(name) || name == "." || name == ".." {
		sum := sha256.Sum256([]byte(spaceID))
		name = "h-" + hex.EncodeToString(sum[:8])
	}
	return name + ".proj"
}

// projectionIndexDir is the directory under cacheDir that holds every
// projection file.
func projectionIndexDir(cacheDir string) string { return filepath.Join(cacheDir, "index") }

// projectionPath is the one file of spaceID's projection. An id that is not a
// plain file name is addressed by its hash instead, so no id can escape dir.
func (p *projector) projectionPath(spaceID string) string {
	return filepath.Join(p.dir, projectionFileName(spaceID))
}

// RemoveSpaceProjection deletes spaceID's persisted read projection under
// cacheDir (`<cache>/index/<space-id>.proj`, named by the same rule the
// projector writes it by) — the other half of `a2a disconnect`'s "remove cache
// for that space" and of a space rename's retirement of the old id. The file is
// disposable (D-001: the next read rebuilds it), and an absent file is success,
// so a re-run is a no-op.
func RemoveSpaceProjection(cacheDir, spaceID string) error {
	if cacheDir == "" {
		return nil // no cache dir: no projection layer, nothing to remove
	}
	if err := os.Remove(filepath.Join(projectionIndexDir(cacheDir), projectionFileName(spaceID))); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("cache: remove projection of space %q: %w", spaceID, err)
	}
	return nil
}

// projectedIndex is the one entry point every former direct buildIndex caller
// uses. head is the mirror's HEAD when the caller already resolved it ("" asks
// here). A nil or disabled projector, an unreadable HEAD, or a manifest that
// cannot be keyed all answer straight from buildIndex.
func projectedIndex(ctx context.Context, p *projector, spaceID, dir, head, ownSystem string, manifest space.Manifest) ([]foldedArtifact, []SkippedFile, error) {
	if !p.enabled() {
		return buildIndex(ctx, spaceID, dir, ownSystem, manifest)
	}
	if head == "" {
		out, err := p.git(ctx, dir, "rev-parse", "--verify", "HEAD")
		if err != nil {
			return buildIndex(ctx, spaceID, dir, ownSystem, manifest)
		}
		head = strings.TrimSpace(out)
	}
	mdig, ok := manifestDigest(manifest)
	if !ok || head == "" {
		return buildIndex(ctx, spaceID, dir, ownSystem, manifest)
	}
	// buildIndex walks the WORKING TREE while HEAD names a commit, so the key
	// carries a fingerprint of the files too: a mirror that differs from its
	// HEAD answers as itself, never as the clean checkout. One stat per file,
	// no process spawned.
	tree, ok := treeFingerprint(dir)
	if !ok {
		return buildIndex(ctx, spaceID, dir, ownSystem, manifest)
	}
	phases := phasesFrom(ctx)
	phases.Mark("projection-key")
	key := projectionKey{Head: head, OwnSystem: ownSystem, Manifest: mdig, Identity: p.identity, Tree: tree}
	path := p.projectionPath(spaceID)

	var prev *orderState
	if raw, err := readBounded(path, projectionMaxBytes); err == nil {
		stored, rest, herr := decodeProjectionHead(raw)
		switch {
		case herr != nil: // damaged or another layout: rebuild and overwrite
		case stored.key == key:
			if fa, sk, derr := decodeProjectionBody(rest); derr == nil {
				return fa, sk, nil
			}
		case stored.key.sameContext(key):
			prev = &stored.order
		}
	}

	phases.Mark("projection-read")
	order, degraded := p.commitOrderFor(ctx, dir, head, prev)
	phases.Mark("git-log")
	fa, sk, err := buildIndexOrdered(ctx, spaceID, dir, ownSystem, manifest, func(context.Context, string) (map[string]int64, error) {
		return order.seq, nil
	})
	if err != nil {
		return nil, nil, err
	}
	if !degraded && p.unchangedSince(ctx, dir, key) {
		// reason: a failed write is not a read failure — the fresh build in hand
		// is the answer, the next read simply rebuilds.
		_ = writeProjection(path, key, order, fa, sk)
	}
	phases.Mark("projection-write")
	return fa, sk, nil
}

// unchangedSince reports whether the mirror still is what key names: the same
// HEAD and the same files as when the build began. A build that raced a sync or
// a funnel write read an input the key does not describe, so its answer is
// served but never stored. Any failure to find out answers false — an unjudged
// mirror is not an unchanged one.
func (p *projector) unchangedSince(ctx context.Context, dir string, key projectionKey) bool {
	cur, err := p.git(ctx, dir, "rev-parse", "--verify", "HEAD")
	if err != nil || strings.TrimSpace(cur) != key.Head {
		return false
	}
	tree, ok := treeFingerprint(dir)
	return ok && tree == key.Tree
}

// treeFingerprint hashes the path, size and modification time of everything
// under dir except .git. It is a staleness key, not a content hash: a rewrite
// that keeps both size and mtime is not detected, which is the same blind spot
// make and rsync accept, and the cost of a miss is one rebuild. ok is false
// when the tree cannot be walked.
func treeFingerprint(dir string) (string, bool) {
	h := sha256.New()
	var line []byte
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Name() == ".git" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, rerr := filepath.Rel(dir, path)
		if rerr != nil {
			return rerr
		}
		line = append(line[:0], rel...)
		if !d.IsDir() {
			info, ierr := d.Info()
			if ierr != nil {
				return ierr
			}
			line = append(line, 0)
			line = strconv.AppendInt(line, info.Size(), 10)
			line = append(line, 0)
			line = strconv.AppendInt(line, info.ModTime().UnixNano(), 10)
		}
		line = append(line, '\n')
		_, _ = h.Write(line) // reason: hash.Hash.Write never returns an error
		return nil
	})
	if err != nil {
		return "", false
	}
	return hex.EncodeToString(h.Sum(nil)), true
}

// commitOrderFor recovers the first-parent order at head. With a previous
// state it logs only prev.head..head when prev.head is on head's own
// first-parent chain at exactly the position its count says; anything else
// (rewritten history, a head only reachable through a second parent, a count
// that does not add up) falls back to the full log. degraded is true when git
// could not answer: the order is then empty, as commitOrder's own fallback is,
// and the result must not be persisted — a degraded answer stored under a good
// key would outlive the condition that caused it.
func (p *projector) commitOrderFor(ctx context.Context, dir, head string, prev *orderState) (orderState, bool) {
	if prev != nil && prev.count > 0 && prev.head == head {
		return *prev, false // same commit, other files: the order is the stored one
	}
	if prev != nil && prev.count > 0 && prev.head != head {
		if st, ok := p.extendOrder(ctx, dir, head, prev); ok {
			return st, false
		}
	}
	out, err := p.git(ctx, dir, "log", "--first-parent", "--reverse", "--name-only", "--format=%x02%H", head, "--")
	if err != nil {
		return orderState{head: head, seq: map[string]int64{}}, true
	}
	seq := map[string]int64{}
	return orderState{head: head, count: appendCommitLog(seq, out, 0), seq: seq}, false
}

func (p *projector) extendOrder(ctx context.Context, dir, head string, prev *orderState) (orderState, bool) {
	chain, err := p.git(ctx, dir, "rev-list", "--first-parent", head, "--")
	if err != nil {
		return orderState{}, false
	}
	shas := strings.Fields(chain)
	n := int64(len(shas))
	// newest first: the old head is the prev.count-th oldest commit of head's chain.
	if prev.count >= n || shas[n-prev.count] != prev.head {
		return orderState{}, false
	}
	out, err := p.git(ctx, dir, "log", "--first-parent", "--reverse", "--name-only", "--format=%x02%H", prev.head+".."+head, "--")
	if err != nil {
		return orderState{}, false
	}
	seq := make(map[string]int64, len(prev.seq))
	for k, v := range prev.seq {
		seq[k] = v
	}
	count := appendCommitLog(seq, out, prev.count)
	if count != n {
		return orderState{}, false
	}
	return orderState{head: head, count: count, seq: seq}, true
}

// appendCommitLog parses `git log --first-parent --reverse --name-only
// --format=%x02%H` output into seq, numbering commits from idx, and returns
// the next index (the number of commits covered). A path keeps the first
// commit that introduced it. commitOrder shares it, so the full and the
// incremental walk number identically.
func appendCommitLog(seq map[string]int64, out string, idx int64) int64 {
	for _, chunk := range strings.Split(out, "\x02") {
		chunk = strings.TrimSpace(chunk)
		if chunk == "" {
			continue
		}
		lines := strings.Split(chunk, "\n")
		for _, p := range lines[1:] {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			if _, exists := seq[p]; !exists {
				seq[p] = idx
			}
		}
		idx++
	}
	return idx
}

// writeProjection stores the projection atomically: a uniquely named temp file
// in the target directory, then a rename, so a concurrent reader (a statusline
// poll beside a CLI verb) sees either the old file or the new one, never half
// of one.
func writeProjection(path string, key projectionKey, order orderState, fa []foldedArtifact, sk []SkippedFile) error {
	raw, err := encodeProjection(key, order, fa, sk)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".proj-*")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(raw)
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr); err != nil {
		_ = os.Remove(tmp.Name()) // reason: best-effort cleanup of a temp file whose write already failed
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		_ = os.Remove(tmp.Name()) // reason: best-effort cleanup of a temp file that never became the projection
		return err
	}
	return nil
}

var crcTable = crc32.MakeTable(crc32.Castagnoli)

func projectionChecksum(b []byte) uint32 { return crc32.Checksum(b, crcTable) }

var errProjectionDamaged = errors.New("cache: projection damaged")

func damaged(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{errProjectionDamaged}, args...)...)
}
