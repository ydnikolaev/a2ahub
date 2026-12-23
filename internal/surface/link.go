package surface

import (
	"os"
	"path"
	"path/filepath"
	"strings"
)

// LinkMode records how a discovery entry was installed for a surface.
type LinkMode string

const (
	// LinkSymlink means the entry is a relative symlink to the skill tree
	// (the preferred form — Claude Code documents symlinked skill
	// directories explicitly).
	LinkSymlink LinkMode = "symlink"
	// LinkStub means the entry is a thin stub SKILL.md pointing back at the
	// skill tree — the fallback used where symlinks are unavailable (e.g.
	// Windows without Developer Mode). The runtime fallback IS the
	// cross-platform mechanism; there is no build-tag branch for it.
	LinkStub LinkMode = "stub"
)

// LinkResult describes one installed discovery entry.
type LinkResult struct {
	// Surface is the row the entry was installed for.
	Surface Surface
	// Path is the repo-relative a2ahub entry, e.g. ".claude/skills/a2ahub".
	Path string
	// Mode is how the entry was installed.
	Mode LinkMode
}

// linkName is the name of the a2ahub entry in every skills folder.
const linkName = "a2ahub"

// linkMarkerTag is the machine-recognizable marker line a stub SKILL.md
// carries. The front matter must lead that file, so the marker is looked for
// anywhere in it. Distinct from provenanceTag: that tag marks an installed
// tree, this one marks a pointer to it.
const linkMarkerTag = "<!-- a2ahub-skill-link -->"

// Link installs a discovery entry for surface s in the repository at root:
// <s.SkillsHome>/a2ahub, leading to the copy of the skill at ssotRel. It tries
// a relative symlink first and falls back to a stub SKILL.md.
//
// An entry already there is ours when it is a link that leads to the copy or a
// stub with linkMarkerTag. Anything else is refused with ErrForeignTarget
// unless force is set, and nothing is written. Every step goes through os.Root,
// so a skills folder that leads out of the repository is refused too.
func Link(root string, s Surface, ssotRel string, force bool) (LinkResult, error) {
	return linkWith(root, s, ssotRel, force, nil)
}

// linkWith is Link with the call that creates a symlink given; nil is os.Root's.
func linkWith(root string, s Surface, ssotRel string, force bool, symlink func(dest, name string) error) (LinkResult, error) {
	entry := filepath.Join(filepath.FromSlash(s.SkillsHome), linkName)
	fail := func(err error) (LinkResult, error) {
		return LinkResult{}, &Error{Op: "Link", Input: entry, Err: err}
	}
	repo, err := os.OpenRoot(root)
	if err != nil {
		return fail(err)
	}
	defer func() { _ = repo.Close() }() // reason: read-only handle on a folder

	info, err := repo.Lstat(entry)
	if err != nil && !absent(err) {
		return fail(err)
	}
	if err == nil {
		owned := stubPage(repo, entry, info) != ""
		if info.Mode()&os.ModeSymlink != 0 {
			owned = leadsTo(repo, entry, ssotRel)
		}
		if !owned && !force {
			return fail(ErrForeignTarget)
		}
		if err := repo.RemoveAll(entry); err != nil {
			return fail(err)
		}
	}
	if err := repo.MkdirAll(filepath.Dir(entry), 0o755); err != nil {
		return fail(err)
	}
	dest, err := filepath.Rel(filepath.Dir(entry), filepath.FromSlash(ssotRel))
	if err != nil {
		return fail(err)
	}
	stub := linkStub(s.SkillsHome, path.Join(ssotRel, entryFile),
		" (repo root)", "`a2a skill install` (or `a2a skill link` to retry the symlink)")
	mode, err := placeLink(repo, entry, dest, stub, symlink)
	if err != nil {
		return fail(err)
	}
	return LinkResult{Surface: s, Path: entry, Mode: mode}, nil
}

// placeLink creates the entry name in root: a symlink to dest, or a folder with
// the stub page where the system refuses to create a link. A nil symlink is
// root's own.
func placeLink(root *os.Root, name, dest, stub string, symlink func(dest, name string) error) (LinkMode, error) {
	if symlink == nil {
		symlink = root.Symlink
	}
	if err := symlink(dest, name); err == nil {
		return LinkSymlink, nil
	}
	if err := writeFileIn(root, filepath.Join(name, entryFile), []byte(stub)); err != nil {
		return "", err
	}
	return LinkStub, nil
}

// linkStub renders the fallback page: valid Agent-Skill front matter, so an
// agent's own skill list shows something sane, then the marker and a pointer to
// the real page. The pointer is prose, not a relative markdown link: the depth
// from a skills folder back to the tree differs per surface.
func linkStub(skillsHome, page, where, refresh string) string {
	return "---\n" +
		"name: a2ahub\n" +
		"description: The a2ahub expert skill — pointer only; the real content lives " +
		"at " + page + ".\n" +
		"---\n\n" +
		linkMarkerTag + "\n" +
		"# a2ahub (link)\n\n" +
		"This is a pointer, not the skill content — a symlink from " + skillsHome +
		"/a2ahub could not be created on this filesystem. Read `" + page + "`" + where +
		" for the operating manual; refresh with " + refresh + ".\n"
}

// stubPage returns the text of the stub at entry, or "" when entry is a symlink
// or holds no page with our marker. An unreadable page is not ours.
func stubPage(root *os.Root, entry string, info os.FileInfo) string {
	if info.Mode()&os.ModeSymlink != 0 {
		return ""
	}
	page := entry
	if info.IsDir() {
		page = filepath.Join(entry, entryFile)
	}
	data, err := root.ReadFile(page)
	if err != nil || !strings.Contains(string(data), linkMarkerTag) {
		return ""
	}
	return string(data)
}

// leadsTo reports whether the symlink at entry leads to the folder rel of the
// same repository: by its text, so a link whose folder is gone still counts, or
// because both are the same folder.
func leadsTo(root *os.Root, entry, rel string) bool {
	dest, err := root.Readlink(entry)
	if err != nil {
		return false
	}
	want := filepath.FromSlash(rel)
	if filepath.IsAbs(dest) {
		return insideAs(root.Name(), dest) == want
	}
	if filepath.Join(filepath.Dir(entry), dest) == want {
		return true
	}
	linked, linkErr := root.Stat(entry)
	folder, dirErr := root.Stat(want)
	return linkErr == nil && dirErr == nil && os.SameFile(linked, folder)
}

// insideAs returns the absolute path dest relative to dir, trying dir as given
// and then its real path, or "" when dest is not below it.
func insideAs(dir, dest string) string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return ""
	}
	bases := []string{abs}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		bases = append(bases, resolved)
	}
	for _, base := range bases {
		if rel, err := filepath.Rel(base, dest); err == nil && filepath.IsLocal(rel) {
			return rel
		}
	}
	return ""
}
