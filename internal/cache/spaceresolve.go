package cache

// spaceresolve.go is the ONE cross-space id-resolution rule (ADR-019's
// sixth named instance; no-silent-yes-2026-08 P2a): given a project's
// connected spaces and an artifact id, which connected space's mirror
// actually holds it.
//
// Before this file, cmd/a2a/wire.go's resolveTargetSpaceRef and
// internal/mcp/wire.go's SpaceOfArtifacts closure each carried their OWN
// copy of the exact same walk — a filepath.WalkDir loop over each
// connected space's mirror, looking for a file literally named "<id>.md".
// ADR-001 forbids internal/mcp importing internal/cli, and cmd/a2a is a
// main package neither side can import, so the two copies could not share
// code directly with each other. ADR-001's own matrix grants internal/cache
// this question instead: it already answers "which artifact is where" one
// level down (resolver_index.go's BuildArtifactIndex), internal/cache
// already imports internal/space (mirror.go), and internal/space imports
// nothing from internal/cache — so this direction has no import cycle.
//
// ResolveArtifactSpace REPLACES both walks and additionally REFUSES rather
// than silently defaulting: an id held by NO connected space's mirror used
// to make each caller's own copy of this rule fall back to the first
// connected space (cmd/a2a/wire.go's former `return cfg.Spaces[0]`) —
// running a write verb against the wrong space, silently, whenever the
// id actually lived in a DIFFERENT connected space than the first. This
// returns ArtifactSpaceNotFoundError instead (REF-025, schemas/errors/v1/
// registry.yaml), naming the id AND every space actually searched, so a
// caller's refusal says what was actually looked at rather than the bare
// "artifact not found" that used to accompany a wrong-space resolution.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ydnikolaev/a2ahub/internal/artifact"
	"github.com/ydnikolaev/a2ahub/internal/host"
	"github.com/ydnikolaev/a2ahub/internal/space"
)

// ArtifactSpaceNotFoundError is ResolveArtifactSpace's refusal when id is
// not held by any connected space's mirror — REF-025. It carries the id
// AND the ids of every space searched (in refs' own order), so a caller
// can print a refusal that names what was actually looked at.
type ArtifactSpaceNotFoundError struct {
	ID       string
	Searched []string
}

// Error names the id and every space whose mirror was WALKED — deliberately
// not "searched". The distinction is this epic's own subject applied to its
// own refusal: a connected space whose mirror has never been cloned is a
// directory that does not exist, the walk finds nothing there, and the space
// is still listed. Saying "searched" would assert that its contents were
// examined, which is more than the walk established. A caller that reads
// "walked" and finds its id genuinely absent knows to check whether that
// mirror is synced — which "searched" would have told it not to bother with.
func (e *ArtifactSpaceNotFoundError) Error() string {
	return fmt.Sprintf(
		"cache: REF-025: artifact %q is not held by any connected space's mirror; spaces walked (a never-cloned mirror is walked and empty, not searched): %s",
		e.ID, strings.Join(e.Searched, ", "))
}

// ResolveArtifactSpace returns the first ref in refs whose mirror (as
// located by mirrorDir) holds a file literally named "<id>.md" anywhere
// below its root, or a *ArtifactSpaceNotFoundError naming id and every
// searched space's id if none does.
//
// mirrorDir is a closure rather than a (projectRoot, space.MachineConfig)
// pair so this function need not depend on how a caller resolves a mirror
// location: cmd/a2a/wire.go and internal/mcp/wire.go each already own that
// pair and close over space.ResolveMirrorLocation themselves.
//
// TWO id families never match this walk, by construction, and a caller
// should not feed them to it expecting resolution:
//   - a contract id (XC-<slug>): its committed path is
//     <slug>/provides/<name>/contract.md (space.Layout.ProvidesContract),
//     never "<id>.md" — the a2a_contract family (both the CLI and MCP
//     surfaces) passes its own explicit space input instead of deriving
//     one from ids.
//   - a data-package id (DP-<system>-...): its committed path is
//     <system>/data/<DP-id>/manifest.json (internal/space's own
//     dataPackageManifestPath), never "<id>.md" either — see
//     ResolveDataPackageSpace, the sibling that answers for it.
//
// Every OTHER envelope type this rule is meant for (XQ/XW/XH/XA/XS via
// space.Layout.Exchange, XR via Layout.Requires, XD via space.Decision) IS
// committed at exactly "<id>.md", which is what makes the walk correct for
// them and structurally incapable of ever resolving the other two.
func ResolveArtifactSpace(refs []space.Ref, mirrorDir func(space.Ref) string, id string) (space.Ref, error) {
	searched := make([]string, 0, len(refs))
	for _, ref := range refs {
		searched = append(searched, ref.ID)
		if mirrorHoldsArtifact(mirrorDir(ref), id) {
			return ref, nil
		}
	}
	return space.Ref{}, &ArtifactSpaceNotFoundError{ID: id, Searched: searched}
}

// DataPackageAmbiguousError is ResolveDataPackageSpace's refusal when more
// than one connected space's mirror holds the package. Unlike
// ArtifactSpaceNotFoundError it is NOT a miss a fetch could cure — a refresh
// can only add holders — so resolveFreshTargetSpaceRef does not retry it.
type DataPackageAmbiguousError struct {
	ID      string
	Holders []string
}

func (e *DataPackageAmbiguousError) Error() string {
	return fmt.Sprintf("cache: data package %q is held by %d connected spaces' mirrors (%s); it cannot be told which one is meant",
		e.ID, len(e.Holders), strings.Join(e.Holders, ", "))
}

// ResolveDataPackageSpace is ResolveArtifactSpace's sibling for the one id
// family that walk cannot answer: a data package (DP-<system>-...) is
// committed under "<system>/data/<DP-id>/" — a directory, never "<id>.md" —
// so the question is whether some top-level section of the mirror holds
// that directory. The section is "any system" on purpose: the package's own
// bytes sit under its producer, but a verifying consumer's report.json sits
// under the consumer's section (internal/space's DataPackageForPath), and
// both are the same space's.
//
// Unlike ResolveArtifactSpace it collects EVERY holder instead of returning
// the first, because a package id held by two spaces is a question the
// caller must put to the user, not one the iteration order may answer:
//   - exactly one holder: that ref;
//   - none: *ArtifactSpaceNotFoundError, the same miss type a caller already
//     refreshes on (a later fetch may have landed it);
//   - several: *DataPackageAmbiguousError;
//   - a mirror that could not be read (anything but "does not exist"): that
//     error, wrapped — a space that could not be judged is not a space that
//     does not hold the package (go-conventions.md anti-pattern 22).
//
// A mirror that was never cloned simply does not exist, so it holds nothing.
// An id that is not a DP- id is refused rather than joined into a path.
func ResolveDataPackageSpace(refs []space.Ref, mirrorDir func(space.Ref) string, id string) (space.Ref, error) {
	parsed, err := artifact.ParseID(id)
	if err != nil || parsed.Prefix != dataPackageIDPrefix {
		return space.Ref{}, fmt.Errorf("cache: %q is not a data package id (DP-...)", id)
	}
	searched := make([]string, 0, len(refs))
	var holders []space.Ref
	for _, ref := range refs {
		searched = append(searched, ref.ID)
		held, err := mirrorHoldsDataPackage(mirrorDir(ref), id)
		if err != nil {
			return space.Ref{}, fmt.Errorf("cache: cannot judge space %q for data package %q: %w", ref.ID, id, err)
		}
		if held {
			holders = append(holders, ref)
		}
	}
	switch len(holders) {
	case 0:
		return space.Ref{}, &ArtifactSpaceNotFoundError{ID: id, Searched: searched}
	case 1:
		return holders[0], nil
	default:
		ids := make([]string, len(holders))
		for i, ref := range holders {
			ids[i] = ref.ID
		}
		return space.Ref{}, &DataPackageAmbiguousError{ID: id, Holders: ids}
	}
}

// dataPackageIDPrefix is the DP- family prefix, spelled once here for the
// same layering reason packageresolver.go's path helpers are: internal/space's
// copy is unexported.
const dataPackageIDPrefix = "DP"

// mirrorHoldsDataPackage reports whether any top-level section of the mirror
// holds "<section>/data/<id>" as a directory. A missing mirror or section is
// "no"; any other failure is an error, never a quiet "no".
func mirrorHoldsDataPackage(mirrorDir, id string) (bool, error) {
	entries, err := os.ReadDir(mirrorDir)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == ".git" {
			continue
		}
		info, err := os.Stat(filepath.Join(mirrorDir, entry.Name(), "data", id))
		switch {
		case err == nil && info.IsDir():
			return true, nil
		case err == nil, errors.Is(err, os.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
			// not a package directory here (a stray file, or no data/ section)
		default:
			return false, err
		}
	}
	return false, nil
}

// lookupFetchTimeout bounds each mirror's fetch in FetchMirrorsForLookup, so one
// unreachable space cannot hold a verb for long.
const lookupFetchTimeout = 30 * time.Second

// FetchMirrorsForLookup fetches every connected mirror, for a caller whose
// ResolveArtifactSpace missed: the walk sees each mirror as of its last sync.
// Every space is attempted. The returned error names the ones not refreshed,
// so a refusal that follows can say its search was incomplete.
func FetchMirrorsForLookup(ctx context.Context, refs []space.Ref, mirrorDir func(space.Ref) string, credential func(space.Ref) host.Credential) error {
	var failures []error
	for _, ref := range refs {
		fetchCtx, cancel := context.WithTimeout(ctx, lookupFetchTimeout)
		err := space.CloneOrFetch(fetchCtx, mirrorDir(ref), ref.RepoURL, credential(ref))
		cancel()
		if err != nil {
			failures = append(failures, fmt.Errorf("space %s: %w", ref.ID, err))
		}
	}
	return errors.Join(failures...)
}

// mirrorHoldsArtifact reports whether mirrorDir contains a file named
// "<id>.md" anywhere below its root — the walk both former copies of this
// rule performed, now performed exactly once.
func mirrorHoldsArtifact(mirrorDir, id string) bool {
	var found bool
	_ = filepath.WalkDir(mirrorDir, func(_ string, d os.DirEntry, err error) error {
		if found {
			return filepath.SkipAll
		}
		if err != nil {
			return nil //nolint:nilerr // reason: best-effort walk — an inaccessible entry just is not a match, and this walk discards WalkDir's overall error too (the same grant both former copies carried)
		}
		// Skip the bare `.git` object store — it never holds artifact files,
		// and walking it wastes work that grows with history (matches
		// internal/cache's own walkers, e.g. walkArtifacts).
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		if !d.IsDir() && d.Name() == id+".md" {
			found = true
		}
		return nil
	})
	return found
}
