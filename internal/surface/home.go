package surface

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Home is where one user's machine keeps the skill. Both paths come from
// cmd/a2a: this package reads no environment.
type Home struct {
	// UserDir is the user's home folder. The agents' folders are below it.
	UserDir string
	// Source is the one folder the skill is written to. The agents' entries
	// lead there.
	Source string

	// symlink replaces the link call in a test, to stand for a system that
	// refuses links. Nil is os.Root's own.
	symlink func(dest, name string) error
}

// IsZero reports whether no home was wired (the catalog path, or a machine with
// no home folder).
func (h Home) IsZero() bool { return h.UserDir == "" || h.Source == "" }

const (
	// tempPrefix starts the name of every temporary entry this package makes.
	tempPrefix = ".a2ahub-tmp-"
	// tempMaxAge is when a temporary entry in the source's parent counts as
	// left over from a crash.
	tempMaxAge = time.Hour
	// swapAttempts bounds how often a write meets another process that swaps
	// the same folder at the same moment.
	swapAttempts = 3
)

func tempName() string { return tempPrefix + rand.Text() }

// InstallSource writes tree to the source folder. A folder that already holds
// exactly this tree is left alone.
func (h Home) InstallSource(tree Tree) error {
	parent, name := filepath.Dir(h.Source), filepath.Base(h.Source)
	if state, err := Inspect(parent, name); err == nil && digestOf(state.Provenance) == tree.digest {
		diff, err := Compare(parent, name, tree)
		if err == nil && diff.Undecidable == "" && diff.Count() == 0 {
			return nil
		}
	}
	return h.writeSource(tree)
}

// Refresh brings the source folder to the tree files and version make. It does
// nothing on a machine where nobody installed the skill (the source's parent is
// missing), for a version that is not X.Y.Z, and when the folder's digest line
// already names this tree. It compares digests, not versions: a local build
// keeps the last release's version while the skill moves.
func (h Home) Refresh(files fs.FS, version string) error {
	if h.IsZero() || !IsRelease(version) {
		return nil
	}
	parent, name := filepath.Dir(h.Source), filepath.Base(h.Source)
	if _, err := os.Stat(parent); err != nil {
		if absent(err) {
			return nil
		}
		return &Error{Op: "Refresh", Input: parent, Err: err}
	}
	tree, err := LoadTree(files, version)
	if err != nil {
		return err
	}
	if state, err := Inspect(parent, name); err == nil && digestOf(state.Provenance) == tree.digest {
		return nil
	}
	return h.writeSource(tree)
}

// writeSource writes the tree to a temporary folder beside the source and swaps
// it in. There is no lock: when another process put the same tree there first,
// that is a success. A crash between the renames leaves the source's parent
// without the source, which the next Refresh sees and repairs.
func (h Home) writeSource(tree Tree) error {
	const op = "InstallSource"
	parent, name := filepath.Dir(h.Source), filepath.Base(h.Source)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return &Error{Op: op, Input: parent, Err: err}
	}
	root, err := os.OpenRoot(parent)
	if err != nil {
		return &Error{Op: op, Input: parent, Err: err}
	}
	defer func() { _ = root.Close() }() // reason: read-only handle on a folder
	sweepTemp(root)

	temp := tempName()
	defer func() { _ = root.RemoveAll(temp) }() // reason: gone after a swap; a leftover is swept by a later write
	if err := tree.writeTo(root, temp); err != nil {
		return &Error{Op: op, Input: h.Source, Err: err}
	}
	for range swapAttempts {
		if err = swapIn(root, temp, name); err == nil {
			return nil
		}
		if state, stateErr := inspectIn(root, name); stateErr == nil && digestOf(state.Provenance) == tree.digest {
			return nil
		}
	}
	return &Error{Op: op, Input: h.Source, Err: err}
}

// sweepTemp removes temporary folders a crashed write left behind. The age
// bound keeps the folder of a write that runs now.
func sweepTemp(root *os.Root) {
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), tempPrefix) {
			continue
		}
		if info, err := entry.Info(); err == nil && time.Since(info.ModTime()) > tempMaxAge {
			_ = root.RemoveAll(entry.Name()) // reason: best effort; the next write tries again
		}
	}
}

// swapIn renames temp to name. Where the entry at name cannot be renamed over (a
// folder with content), it is renamed aside first and removed after.
func swapIn(root *os.Root, temp, name string) error {
	if err := root.Rename(temp, name); err == nil {
		return nil
	}
	aside := tempName()
	if err := root.Rename(name, aside); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("move the old entry aside: %w", err)
	}
	if err := root.Rename(temp, name); err != nil {
		return fmt.Errorf("move the new entry into place: %w", err)
	}
	_ = root.RemoveAll(aside) // reason: the new entry stands; a leftover is swept by a later write
	return nil
}

// LinkState is what stands at one of the agents' entries.
type LinkState string

const (
	// LinkReady means the entry leads to the source.
	LinkReady LinkState = "ready"
	// LinkMissing means nothing is there.
	LinkMissing LinkState = "missing"
	// LinkDangling means it is a symlink to nothing. It holds no content.
	LinkDangling LinkState = "dangling"
	// LinkOlder means an earlier a2ahub install put it there and it does not
	// lead to the source.
	LinkOlder LinkState = "older"
	// LinkForeign means a2ahub did not put it there.
	LinkForeign LinkState = "foreign"
)

// HomeLink is one a2ahub entry in an agent's folder of the user's home.
type HomeLink struct {
	// Path is the entry's absolute path.
	Path string
	// State is what stood there when it was looked at.
	State LinkState
	// Err says why the entry could not be read or, from InstallLinks, could
	// not be made to lead to the source.
	Err error
}

// Links reads the state of the entries this machine needs: ~/.agents/skills
// always, ~/.claude/skills only when ~/.claude exists. No other agent's folder
// is read.
func (h Home) Links() []HomeLink {
	folders := []string{filepath.Join(h.UserDir, ".agents")}
	claude := filepath.Join(h.UserDir, ".claude")
	if info, err := os.Stat(claude); err == nil && info.IsDir() {
		folders = append(folders, claude)
	}
	links := make([]HomeLink, 0, len(folders))
	for _, folder := range folders {
		link := HomeLink{Path: filepath.Join(folder, "skills", linkName)}
		link.State, link.Err = h.stateOf(link.Path)
		links = append(links, link)
	}
	return links
}

// LinksReady reports whether every entry this machine needs leads to the source.
func (h Home) LinksReady() bool {
	for _, link := range h.Links() {
		if link.State != LinkReady {
			return false
		}
	}
	return true
}

func (h Home) stateOf(entry string) (LinkState, error) {
	info, err := os.Lstat(entry)
	if absent(err) {
		return LinkMissing, nil
	}
	if err != nil {
		return LinkForeign, &Error{Op: "Link", Input: entry, Err: err}
	}
	if info.Mode()&os.ModeSymlink != 0 {
		linked, err := os.Stat(entry)
		if errors.Is(err, fs.ErrNotExist) {
			return LinkDangling, nil
		}
		source, sourceErr := os.Stat(h.Source)
		if err == nil && sourceErr == nil && os.SameFile(linked, source) {
			return LinkReady, nil
		}
	}
	folder := os.DirFS(entry)
	// An unreadable page carries no marker, so the entry counts as foreign.
	marker, _ := fs.ReadFile(folder, provenanceFile) // reason: no marker read, no ownership
	page, _ := fs.ReadFile(folder, entryFile)        // reason: no marker read, no ownership
	switch {
	case strings.Contains(string(page), linkMarkerTag):
		if strings.Contains(string(page), "`"+h.sourcePage()+"`") {
			return LinkReady, nil
		}
		return LinkOlder, nil
	case strings.HasPrefix(string(marker), provenanceTag):
		return LinkOlder, nil
	}
	return LinkForeign, nil
}

// sourcePage is the page a stub names: the absolute path of the source's
// SKILL.md.
func (h Home) sourcePage() string { return filepath.Join(h.Source, entryFile) }

// InstallLinks makes every entry Links returns lead to the source. Something
// a2ahub did not put there is refused with ErrForeignTarget unless force is
// set; one refusal does not stop the other entry. The caller reads Err of each.
func (h Home) InstallLinks(force bool) []HomeLink {
	links := h.Links()
	for i, link := range links {
		if link.Err != nil {
			continue
		}
		if link.State == LinkForeign && !force {
			links[i].Err = &Error{Op: "Link", Input: link.Path, Err: ErrForeignTarget}
			continue
		}
		if err := h.installLink(link); err != nil {
			links[i].Err = &Error{Op: "Link", Input: link.Path, Err: err}
		}
	}
	return links
}

func (h Home) installLink(link HomeLink) error {
	folder := filepath.Dir(link.Path)
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return fmt.Errorf("create folder: %w", err)
	}
	// People keep ~/.claude as a link into a dotfiles folder, and a relative
	// link is read from where it really is, so both ends are real paths.
	folder, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return fmt.Errorf("resolve folder: %w", err)
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(h.Source))
	if err != nil {
		return fmt.Errorf("resolve source: %w", err)
	}
	source := filepath.Join(parent, filepath.Base(h.Source))
	dest, err := filepath.Rel(folder, source)
	if err != nil { // two drives on Windows: no relative path exists
		dest = source
	}
	if present, err := os.Readlink(link.Path); err == nil && present == dest {
		return nil
	}

	root, err := os.OpenRoot(folder)
	if err != nil {
		return fmt.Errorf("open folder: %w", err)
	}
	defer func() { _ = root.Close() }() // reason: read-only handle on a folder
	temp := tempName()
	defer func() { _ = root.RemoveAll(temp) }() // reason: gone after a swap; only a failed one leaves it
	stub := linkStub(folder, h.sourcePage(), "", "`a2a skill install`, which also tries the link again")
	if _, err := placeLink(root, temp, dest, stub, h.symlink); err != nil {
		return err
	}
	return swapIn(root, temp, filepath.Base(link.Path))
}
