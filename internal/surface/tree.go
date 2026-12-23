package surface

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	// treeRoot is the folder the embedded skill sits in (skill.Files).
	treeRoot = "a2ahub"
	// entryFile is the page an agent loads first.
	entryFile = "SKILL.md"
	// provenanceFile is the marker file every install writes at the root of
	// the tree: it says what the tree is and that a refresh may overwrite it.
	provenanceFile = "PROVENANCE.md"
	// provenanceTag is the first line of provenanceFile. An install checks for
	// it to tell "our folder, refresh freely" from "someone else's, refuse".
	provenanceTag = "<!-- a2ahub-skill-install -->"
	// digestPrefix and digestSuffix wrap the digest line of provenanceFile.
	digestPrefix = "<!-- a2ahub-skill-tree: "
	digestSuffix = " -->"
)

var releasePattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

// IsRelease reports whether version is exactly X.Y.Z. It is stricter than
// internal/version's parser, which also takes "v1" and "1.2": the value goes
// into the repository line as it is, and a development build must never write
// one or rewrite the machine's skill.
func IsRelease(version string) bool { return releasePattern.MatchString(version) }

// Tree is the skill as one binary installs it: the embedded files with the
// version stamped into SKILL.md. Every write and every comparison uses it.
type Tree struct {
	version string
	files   map[string][]byte // by slash path below the skill folder
	paths   []string          // the keys of files, sorted
	digest  string
}

// LoadTree reads the embedded skill (rooted at "a2ahub/") and stamps version
// into the front matter of its SKILL.md. The source page carries no version.
func LoadTree(files fs.FS, version string) (Tree, error) {
	const op = "LoadTree"
	tree := Tree{version: version, files: map[string][]byte{}}
	err := fs.WalkDir(files, treeRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(files, p)
		if err != nil {
			return fmt.Errorf("read %s: %w", p, err)
		}
		rel := strings.TrimPrefix(p, treeRoot+"/")
		if rel == entryFile {
			if data, err = stampVersion(data, version); err != nil {
				return err
			}
		}
		tree.files[rel] = data
		tree.paths = append(tree.paths, rel)
		return nil
	})
	if err != nil {
		return Tree{}, &Error{Op: op, Input: treeRoot, Err: err}
	}
	slices.Sort(tree.paths)
	sum := sha256.New()
	for _, rel := range tree.paths {
		// The length keeps two different splits of the same bytes apart.
		_, _ = fmt.Fprintf(sum, "%s\x00%d\x00", rel, len(tree.files[rel])) // reason: a hash write never fails
		_, _ = sum.Write(tree.files[rel])                                  // reason: a hash write never fails
	}
	tree.digest = hex.EncodeToString(sum.Sum(nil))
	return tree, nil
}

// Len is the number of skill files, without the provenance file.
func (t Tree) Len() int { return len(t.paths) }

// stampVersion adds the metadata block before the line that closes the front
// matter.
func stampVersion(page []byte, version string) ([]byte, error) {
	const open, closing = "---\n", "\n---\n"
	end := bytes.Index(page, []byte(closing))
	if !bytes.HasPrefix(page, []byte(open)) || end < 0 {
		return nil, ErrNoFrontMatter
	}
	stamp := "\nmetadata:\n  version: \"" + version + "\""
	return slices.Concat(page[:end], []byte(stamp), page[end:]), nil
}

// provenance renders PROVENANCE.md: the marker, then what the tree is, where it
// came from and how to refresh it, then the digest line.
func (t Tree) provenance() []byte {
	return []byte(provenanceTag + "\n" +
		"# a2ahub skill — installed artifact\n\n" +
		"Written by `a2a skill install` / `a2a init` (a2a " + t.version + ").\n" +
		"Source: github.com/ydnikolaev/a2ahub — skill/a2ahub/.\n\n" +
		"**Do not hand-edit** — refresh with `a2a skill install`.\n\n" +
		"a2ahub is the protocol for typed cross-system artifact exchange. Start at " +
		"[SKILL.md](SKILL.md); the `a2a` binary is the source of truth for command " +
		"syntax and validation (this tree defers to it, never restates it).\n\n" +
		digestPrefix + t.digest + digestSuffix + "\n")
}

// writeTo writes the whole tree into the folder dir of root. The provenance
// file goes first, so an interrupted write leaves a folder the next install
// still recognizes as its own.
func (t Tree) writeTo(root *os.Root, dir string) error {
	if err := writeFileIn(root, filepath.Join(dir, provenanceFile), t.provenance()); err != nil {
		return err
	}
	for _, rel := range t.paths {
		if err := writeFileIn(root, filepath.Join(dir, filepath.FromSlash(rel)), t.files[rel]); err != nil {
			return err
		}
	}
	return nil
}

func writeFileIn(root *os.Root, name string, data []byte) error {
	if err := root.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return fmt.Errorf("create folder: %w", err)
	}
	if err := root.WriteFile(name, data, 0o644); err != nil {
		return fmt.Errorf("write file: %w", err)
	}
	return nil
}

// Install writes tree into the folder rel of the repository at root and returns
// the number of skill files written. A folder that holds something else is
// refused with ErrForeignTarget unless force is set. A folder it may replace is
// emptied first, so no stale file stays.
func Install(root, rel string, tree Tree, force bool) (int, error) {
	const op = "Install"
	repo, err := os.OpenRoot(root)
	if err != nil {
		return 0, &Error{Op: op, Input: root, Err: err}
	}
	defer func() { _ = repo.Close() }() // reason: read-only handle on a folder
	dir := filepath.FromSlash(rel)
	state, err := inspectIn(repo, dir)
	if err != nil {
		return 0, &Error{Op: op, Input: rel, Err: err}
	}
	if state.NonEmpty && !state.Owned && !force {
		return 0, &Error{Op: op, Input: rel, Err: ErrForeignTarget}
	}
	if state.NonEmpty {
		if err := repo.RemoveAll(dir); err != nil {
			return 0, &Error{Op: op, Input: rel, Err: err}
		}
	}
	if err := tree.writeTo(repo, dir); err != nil {
		return 0, &Error{Op: op, Input: rel, Err: err}
	}
	return tree.Len(), nil
}

// TreeState is what an install finds in a folder before it writes there.
type TreeState struct {
	// NonEmpty is true when the folder exists and holds at least one entry.
	NonEmpty bool
	// Owned is true when it carries a2ahub's provenance marker.
	Owned bool
	// Provenance is the text of PROVENANCE.md, empty unless Owned.
	Provenance string
}

// Inspect reads the state of the folder rel under root. A root that does not
// exist holds nothing.
func Inspect(root, rel string) (TreeState, error) {
	dir, err := os.OpenRoot(root)
	if errors.Is(err, fs.ErrNotExist) {
		return TreeState{}, nil
	}
	if err != nil {
		return TreeState{}, &Error{Op: "Inspect", Input: root, Err: err}
	}
	defer func() { _ = dir.Close() }() // reason: read-only handle on a folder
	state, err := inspectIn(dir, filepath.FromSlash(rel))
	if err != nil {
		return TreeState{}, &Error{Op: "Inspect", Input: rel, Err: err}
	}
	return state, nil
}

func inspectIn(root *os.Root, dir string) (TreeState, error) {
	entries, err := fs.ReadDir(root.FS(), filepath.ToSlash(dir))
	if errors.Is(err, fs.ErrNotExist) || (err == nil && len(entries) == 0) {
		return TreeState{}, nil
	}
	if err != nil {
		return TreeState{}, fmt.Errorf("read folder: %w", err)
	}
	// An absent or unreadable marker file means "not ours", never an error.
	data, _ := root.ReadFile(filepath.Join(dir, provenanceFile)) // reason: no marker read, no ownership
	if !bytes.HasPrefix(data, []byte(provenanceTag)) {
		return TreeState{NonEmpty: true}, nil
	}
	return TreeState{NonEmpty: true, Owned: true, Provenance: string(data)}, nil
}

// digestOf returns the digest line's value, or "" when there is none.
func digestOf(provenance string) string {
	_, rest, found := strings.Cut(provenance, digestPrefix)
	if !found {
		return ""
	}
	digest, _, _ := strings.Cut(rest, digestSuffix)
	return digest
}

// TreeDiff is Compare's verdict: three classes of difference, reported apart
// because they are three different defects, each sorted.
type TreeDiff struct {
	// Total is the number of files the tree carries.
	Total      int
	Missing    []string // in the tree, absent on disk
	Modified   []string // in both, bytes differ
	Unexpected []string // on disk, absent from the tree
	// Undecidable is the first disk path that could not be read. The walk
	// stops there: an unreadable file is neither equal nor different.
	Undecidable string
}

// Count is the number of files that differ.
func (d TreeDiff) Count() int { return len(d.Missing) + len(d.Modified) + len(d.Unexpected) }

// Compare compares the folder rel under root with tree. Only PROVENANCE.md at
// the folder's own root is exempt: a file of that name deeper down is not. A
// failed disk read is reported in Undecidable, not as an error.
func Compare(root, rel string, tree Tree) (TreeDiff, error) {
	repo, err := os.OpenRoot(root)
	if err != nil {
		return TreeDiff{}, &Error{Op: "Compare", Input: root, Err: err}
	}
	defer func() { _ = repo.Close() }() // reason: read-only handle on a folder
	return compareIn(repo.FS(), rel, tree), nil
}

func compareIn(disk fs.FS, dir string, tree Tree) TreeDiff {
	diff := TreeDiff{Total: tree.Len()}
	found := map[string]bool{}
	walkErr := fs.WalkDir(disk, dir, func(p string, d fs.DirEntry, err error) error {
		rel := strings.TrimPrefix(strings.TrimPrefix(p, dir), "/")
		if err != nil {
			diff.Undecidable = path.Join(".", rel)
			return err
		}
		if !d.IsDir() && rel != provenanceFile {
			found[rel] = true
		}
		return nil
	})
	if walkErr != nil {
		return diff
	}
	for _, rel := range tree.paths {
		if !found[rel] {
			diff.Missing = append(diff.Missing, rel)
			continue
		}
		delete(found, rel)
		data, err := fs.ReadFile(disk, path.Join(dir, rel))
		if err != nil {
			return TreeDiff{Total: diff.Total, Undecidable: rel}
		}
		if !bytes.Equal(data, tree.files[rel]) {
			diff.Modified = append(diff.Modified, rel)
		}
	}
	for rel := range found {
		diff.Unexpected = append(diff.Unexpected, rel)
	}
	slices.Sort(diff.Unexpected)
	return diff
}
