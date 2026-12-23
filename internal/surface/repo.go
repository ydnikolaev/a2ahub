package surface

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// OldCopyDir is where an install up to 0.27.5 put the skill in every
// repository. A copy is there now only when skill_dir records it.
const OldCopyDir = ".a2ahub/skill"

const (
	agentsFile = "AGENTS.md"
	claudeFile = "CLAUDE.md"
	// blockStart and blockEnd delimit the block earlier versions of a2a init
	// wrote into both files.
	blockStart = "<!-- a2ahub:pointer:start"
	blockEnd   = "<!-- a2ahub:pointer:end"
)

// earlierLinkHomes are the skills folders of a repository in which earlier
// installs, or a person following their advice, linked OldCopyDir.
var earlierLinkHomes = []string{".claude/skills", ".agents/skills", ".codex/skills", ".dsh/skills"}

// repoLine matches a line WriteLine wrote, for any version and command.
var repoLine = regexp.MustCompile(`^(- )?a2ahub: adapted to `)

// HasEarlierInstall reports whether an earlier install left something in the
// folder at root: its copy, a link to it, the marked block or a2ahub's line. A
// path that cannot be read, or that leads out of the folder, counts as nothing.
func HasEarlierInstall(root string) bool {
	repo, err := os.OpenRoot(root)
	if err != nil {
		return false
	}
	defer func() { _ = repo.Close() }() // reason: read-only handle on a folder
	if state, err := inspectIn(repo, OldCopyDir); err == nil && state.Owned {
		return true
	}
	for _, home := range earlierLinkHomes {
		if found, err := isEarlierLink(repo, path.Join(home, linkName), ""); err == nil && found {
			return true
		}
	}
	for _, name := range []string{agentsFile, claudeFile} {
		data, err := repo.ReadFile(name)
		if err != nil {
			continue
		}
		for row := range strings.Lines(string(data)) {
			if startsWith(row, blockStart) || (name == agentsFile && repoLine.MatchString(row)) {
				return true
			}
		}
	}
	return false
}

// CleanRepo removes what earlier installs left in the repository at root: the
// copy at OldCopyDir when it has our marker, and the a2ahub entries that lead to
// it. recorded is the repository's skill_dir: a copy recorded there is wanted,
// and so are its links. It returns the removed paths. A path that leads out of
// the repository is refused and named, and the others are still cleaned.
func CleanRepo(root, recorded string) ([]string, error) {
	const op = "CleanRepo"
	if recorded == OldCopyDir || strings.HasPrefix(recorded, OldCopyDir+"/") {
		return nil, nil
	}
	repo, err := os.OpenRoot(root)
	if err != nil {
		return nil, &Error{Op: op, Input: root, Err: err}
	}
	defer func() { _ = repo.Close() }() // reason: read-only handle on a folder

	var ours, removed []string
	var failed []error
	fail := func(name string, err error) {
		if !absent(err) {
			failed = append(failed, &Error{Op: op, Input: name, Err: err})
		}
	}
	// Judge everything before the first removal: one link may reach the copy
	// through another, and a link may be known only by the folder it leads to.
	for _, home := range earlierLinkHomes {
		entry := path.Join(home, linkName)
		found, err := isEarlierLink(repo, entry, recorded)
		if err != nil {
			fail(entry, err)
		} else if found {
			ours = append(ours, entry)
		}
	}
	state, err := inspectIn(repo, OldCopyDir)
	if err != nil {
		fail(OldCopyDir, err)
	} else if state.Owned {
		ours = append(ours, OldCopyDir)
	}
	for _, name := range ours {
		if err := repo.RemoveAll(name); err != nil {
			fail(name, err)
			continue
		}
		removed = append(removed, name)
	}
	if state.Owned {
		// Remove refuses a folder that still holds something, which is wanted.
		if parent := path.Dir(OldCopyDir); repo.Remove(parent) == nil {
			removed = append(removed, parent)
		}
	}
	return removed, errors.Join(failed...)
}

// isEarlierLink reports whether entry is a link to OldCopyDir or a stub with our
// marker. A stub that names the recorded copy is not: a2a skill link made it for
// that copy.
func isEarlierLink(repo *os.Root, entry, recorded string) (bool, error) {
	name := filepath.FromSlash(entry)
	info, err := repo.Lstat(name)
	if absent(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read entry: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return leadsTo(repo, name, OldCopyDir), nil
	}
	stub := stubPage(repo, name, info)
	if stub == "" {
		return false, nil
	}
	return recorded == "" || !strings.Contains(stub, "`"+path.Join(recorded, entryFile)+"`"), nil
}

// WriteLine leaves exactly one a2ahub line in the AGENTS.md of the repository at
// root, naming version, and removes the marked block from AGENTS.md and
// CLAUDE.md. It returns the names of the files whose bytes changed, so a second
// call returns none. A version that is not X.Y.Z writes nothing and returns
// ErrNotRelease.
func WriteLine(root, version string) ([]string, error) {
	const op = "WriteLine"
	if !IsRelease(version) {
		return nil, &Error{Op: op, Input: version, Err: ErrNotRelease}
	}
	repo, err := os.OpenRoot(root)
	if err != nil {
		return nil, &Error{Op: op, Input: root, Err: err}
	}
	defer func() { _ = repo.Close() }() // reason: read-only handle on a folder

	var changed []string
	var failed []error
	for _, file := range []struct{ name, line string }{
		{agentsFile, "a2ahub: adapted to " + version + "; install: `a2a skill install`"},
		{claudeFile, ""},
	} {
		wrote, err := rewrite(repo, file.name, file.line)
		if err != nil {
			failed = append(failed, &Error{Op: op, Input: file.name, Err: err})
		}
		if wrote {
			changed = append(changed, file.name)
		}
	}
	return changed, errors.Join(failed...)
}

// rewrite puts line into the file name, or only removes the block when line is
// empty. A missing file is created for a line only.
func rewrite(repo *os.Root, name, line string) (bool, error) {
	data, err := repo.ReadFile(name)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, fmt.Errorf("read file: %w", err)
	}
	text, err := adaptText(string(data), line)
	if err != nil || text == string(data) {
		return false, err
	}
	if err := repo.WriteFile(name, []byte(text), 0o644); err != nil {
		return false, fmt.Errorf("write file: %w", err)
	}
	return true, nil
}

// adaptText returns text without the marked block and with line as its only
// a2ahub line. The line takes the place of the block, or of the first a2ahub
// line, whose "- " it keeps; with neither it goes to the end after a blank line.
// An empty line only removes the block.
func adaptText(text, line string) (string, error) {
	var kept []string
	at, prefix, ending := -1, "", ""
	inBlock, hadBlock := false, false
	for row := range strings.Lines(text) {
		body := strings.TrimRight(row, "\r\n")
		switch {
		case startsWith(row, blockStart):
			if inBlock {
				return text, ErrOpenBlock
			}
			inBlock = true
		case inBlock:
			if !startsWith(row, blockEnd) {
				continue
			}
			inBlock = false
			if !hadBlock {
				hadBlock = true
				at, prefix, ending = len(kept), "", row[len(body):]
			}
		case line != "" && repoLine.MatchString(body):
			if at < 0 {
				at, prefix, ending = len(kept), repoLine.FindStringSubmatch(body)[1], row[len(body):]
			}
		default:
			kept = append(kept, row)
		}
	}
	if inBlock {
		return text, ErrOpenBlock
	}
	if at < 0 {
		return appendLine(text, line), nil
	}
	head, tail := strings.Join(kept[:at], ""), strings.Join(kept[at:], "")
	if line == "" {
		if tail == "" {
			head = dropBlankEnd(head)
		}
		return head + tail, nil
	}
	return head + prefix + line + ending + tail, nil
}

func startsWith(row, marker string) bool {
	return strings.HasPrefix(strings.TrimSpace(row), marker)
}

// appendLine adds line after a blank line, with the line ending text has.
func appendLine(text, line string) string {
	if line == "" {
		return text
	}
	ending := "\n"
	if strings.Contains(text, "\r\n") {
		ending = "\r\n"
	}
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += ending
	}
	if text != "" && dropBlankEnd(text) == text {
		text += ending
	}
	return text + line + ending
}

// dropBlankEnd removes one blank line at the end of text: the old writer put it
// before its block.
func dropBlankEnd(text string) string {
	for _, ending := range []string{"\r\n", "\n"} {
		if rest, found := strings.CutSuffix(text, ending); found && strings.HasSuffix(rest, "\n") {
			return rest
		}
	}
	return text
}
