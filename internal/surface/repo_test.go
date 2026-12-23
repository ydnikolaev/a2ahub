// size: small
package surface

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const testBlock = "<!-- a2ahub:pointer:start (managed by `a2a init --agents-pointer`) -->\n" +
	"## a2ahub\n\nold text\n" +
	"<!-- a2ahub:pointer:end -->\n"

// seedCopy puts an earlier install's copy into the repository at root.
func seedCopy(t *testing.T, root string) {
	t.Helper()
	if _, err := Install(root, OldCopyDir, testTree(t, "0.27.5"), false); err != nil {
		t.Fatal(err)
	}
}

// skillEntry is the a2ahub entry in the skills folder of one agent.
func skillEntry(root, agent string) string {
	return filepath.Join(root, agent, "skills", linkName)
}

func removeAll(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
	}
}

// assertCleanKeeps runs the clean-up and wants no path removed and no byte
// changed.
func assertCleanKeeps(t *testing.T, root, recorded string) {
	t.Helper()
	before := snapshot(t, root)
	if removed, err := CleanRepo(root, recorded); err != nil || len(removed) != 0 {
		t.Errorf("CleanRepo = %v, %v, want nothing removed", removed, err)
	}
	if after := snapshot(t, root); after != before {
		t.Errorf("the clean-up changed:\n%s\nwant\n%s", after, before)
	}
}

// The parts run in order on one repository: each starts from what the one before
// it left.
func TestCleanRepo(t *testing.T) {
	t.Parallel()
	world := t.TempDir()
	root := filepath.Join(world, "repo")
	put(t, filepath.Join(root, ".gitignore"), "node_modules/\n.a2ahub/\n")
	put(t, filepath.Join(root, ".claude", "skills", "other", entryFile), "neighbour\n")
	cleanEarlierInstall(t, root)

	// What a2ahub did not install stays, and so does the stub of a copy recorded
	// elsewhere.
	put(t, filepath.Join(root, ".a2ahub", "skill", entryFile), "no marker\n")
	put(t, filepath.Join(root, "skill", "a2ahub", entryFile), "the source\n")
	link(t, "../../skill/a2ahub", skillEntry(root, ".claude"))
	put(t, filepath.Join(skillEntry(root, ".agents"), entryFile), "mine\n")
	assertCleanKeeps(t, root, "")
	put(t, filepath.Join(skillEntry(root, ".dsh"), entryFile), linkStub(".dsh/skills", "docs/a2a/SKILL.md", "", ""))
	assertCleanKeeps(t, root, "docs/a2a")

	// A file beside the copy keeps .a2ahub.
	removeAll(t, filepath.Join(root, ".a2ahub"))
	seedCopy(t, root)
	notes := filepath.Join(root, ".a2ahub", "notes.md")
	put(t, notes, "mine\n")
	if _, err := CleanRepo(root, "docs/a2a"); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(root, OldCopyDir)) || !exists(notes) {
		t.Error("want the copy gone and notes.md kept")
	}

	removeAll(t, filepath.Join(root, ".a2ahub"), skillEntry(root, ".claude"), skillEntry(root, ".dsh"))
	refuseCopyOutside(t, root, filepath.Join(world, "outside"))
}

// cleanEarlierInstall seeds a copy and its four links: they stay while skill_dir
// records the copy, and go when it does not. The rest of root stays.
func cleanEarlierInstall(t *testing.T, root string) {
	t.Helper()
	before := snapshot(t, root)
	seedCopy(t, root)
	link(t, "../../.a2ahub/skill", skillEntry(root, ".claude"))
	link(t, filepath.Join(root, ".a2ahub", "skill"), skillEntry(root, ".codex"))
	link(t, "../../.claude/skills/a2ahub", skillEntry(root, ".agents"))
	put(t, filepath.Join(skillEntry(root, ".dsh"), entryFile), linkStub(".dsh/skills", ".a2ahub/skill/SKILL.md", "", ""))
	if !HasEarlierInstall(root) {
		t.Error("HasEarlierInstall is false in a repository with a copy")
	}
	assertCleanKeeps(t, root, OldCopyDir)

	removed, err := CleanRepo(root, "")
	if err != nil || len(removed) != 6 {
		t.Fatalf("CleanRepo = %v, %v, want four links, the copy and .a2ahub", removed, err)
	}
	for _, empty := range []string{".codex/skills", ".codex", ".agents/skills", ".agents", ".dsh/skills", ".dsh"} {
		if err := os.Remove(filepath.Join(root, empty)); err != nil {
			t.Errorf("%s is not empty after the clean-up: %v", empty, err)
		}
	}
	if after := snapshot(t, root); after != before {
		t.Errorf("after the clean-up:\n%s\nwant\n%s", after, before)
	}
	if HasEarlierInstall(root) {
		t.Error("HasEarlierInstall is true after the clean-up")
	}
	assertCleanKeeps(t, root, "")
}

// refuseCopyOutside makes .a2ahub a link that leads out of the repository.
func refuseCopyOutside(t *testing.T, root, outside string) {
	t.Helper()
	put(t, filepath.Join(outside, "keep.md"), "keep\n")
	if _, err := Install(outside, "skill", testTree(t, "0.27.5"), false); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, outside)
	link(t, outside, filepath.Join(root, ".a2ahub"))
	link(t, "../../.a2ahub/skill", skillEntry(root, ".claude"))
	removed, err := CleanRepo(root, "")
	if err == nil || !strings.Contains(err.Error(), OldCopyDir) {
		t.Errorf("err = %v, want one that names %s", err, OldCopyDir)
	}
	if len(removed) != 1 {
		t.Errorf("removed %v, want the link inside the repository only", removed)
	}
	if after := snapshot(t, outside); after != before {
		t.Errorf("the folder outside changed:\n%s\nwant\n%s", after, before)
	}
}

// repoLineShape is REQ-6's pattern: what a reader of the line may rely on.
var repoLineShape = regexp.MustCompile("(?m)^(- )?a2ahub: adapted to [0-9]+\\.[0-9]+\\.[0-9]+; install: `a2a [^`]+`\r?$")

const testLine = "a2ahub: adapted to 1.2.3; install: `a2a skill install`"

func TestWriteLine(t *testing.T) {
	t.Parallel()
	const old = "a2ahub: adapted to 1.0.0; install: `a2a skill install`"
	for _, tc := range []struct{ name, start, want string }{
		{"a block alone", testBlock, testLine + "\n"},
		{"a block with text around it", "# Agents\n\n" + testBlock + "\n## Rules\n", "# Agents\n\n" + testLine + "\n\n## Rules\n"},
		{"an old line", "# Agents\n\n" + old + "\nafter\n", "# Agents\n\n" + testLine + "\nafter\n"},
		{"an old line in a list", "- devkit: adapted\n- " + old + "\n- other\n", "- devkit: adapted\n- " + testLine + "\n- other\n"},
		{"two lines", "- " + old + "\ntext\n" + old + "\n", "- " + testLine + "\ntext\n"},
		{"a block and a line", old + "\n\n" + testBlock, "\n" + testLine + "\n"},
		{"no line", "# Agents\n", "# Agents\n\n" + testLine + "\n"},
		{"no line and no newline at the end", "# Agents", "# Agents\n\n" + testLine + "\n"},
		{"no line after a blank one", "# Agents\n\n", "# Agents\n\n" + testLine + "\n"},
		{"an old line with no newline at the end", "# Agents\n" + old, "# Agents\n" + testLine},
		{"no text", "", testLine + "\n"},
		{"a block with CRLF", "# Agents\r\n\r\n" + strings.ReplaceAll(testBlock, "\n", "\r\n") + "end\r\n", "# Agents\r\n\r\n" + testLine + "\r\nend\r\n"},
		{"no line with CRLF", "# Agents\r\n", "# Agents\r\n\r\n" + testLine + "\r\n"},
	} {
		got, err := adaptText(tc.start, testLine)
		if err != nil || got != tc.want {
			t.Errorf("%s: %q, %v, want %q", tc.name, got, err, tc.want)
		}
		if n := len(repoLineShape.FindAllString(got, -1)); n != 1 {
			t.Errorf("%s: %d lines match the agreed shape, want 1", tc.name, n)
		}
		if again, err := adaptText(got, testLine); err != nil || again != got {
			t.Errorf("%s: the second run gives %q, %v, want no change", tc.name, again, err)
		}
	}
	world := t.TempDir()
	writeLineToFiles(t, filepath.Join(world, "repo"))
	writeLineThroughLinks(t, filepath.Join(world, "linked"), filepath.Join(world, "shared.md"))
}

func writeLineToFiles(t *testing.T, root string) {
	t.Helper()
	agents, claude := filepath.Join(root, agentsFile), filepath.Join(root, claudeFile)
	put(t, claude, "# Claude\n\n"+testBlock)
	if !HasEarlierInstall(root) {
		t.Error("HasEarlierInstall does not see the block")
	}
	if changed, err := WriteLine(root, "1.2.3"); err != nil || strings.Join(changed, " ") != "AGENTS.md CLAUDE.md" {
		t.Fatalf("WriteLine = %v, %v, want both files changed", changed, err)
	}
	if a, c := text(t, agents), text(t, claude); a != testLine+"\n" || c != "# Claude\n" {
		t.Errorf("AGENTS.md = %q, CLAUDE.md = %q, want the line and the text without the block", a, c)
	}
	if !HasEarlierInstall(root) {
		t.Error("HasEarlierInstall does not see the line")
	}
	if changed, err := WriteLine(root, "1.2.3"); err != nil || len(changed) != 0 {
		t.Errorf("the second run = %v, %v, want nothing changed", changed, err)
	}

	for _, tc := range []struct {
		name, start, version string
		want                 error
	}{
		{"a start marker alone", "# Agents\n\n<!-- a2ahub:pointer:start -->\nold text\n", "1.2.3", ErrOpenBlock},
		{"a second start before the end marker", "<!-- a2ahub:pointer:start -->\nmine\n" + testBlock, "1.2.3", ErrOpenBlock},
		{"a development build", testBlock, "dev", ErrNotRelease},
	} {
		put(t, agents, tc.start)
		before := snapshot(t, root)
		_, err := WriteLine(root, tc.version)
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
		if errors.Is(tc.want, ErrOpenBlock) && !strings.Contains(err.Error(), agentsFile) {
			t.Errorf("%s: %v does not name AGENTS.md", tc.name, err)
		}
		if after := snapshot(t, root); after != before {
			t.Errorf("%s changed:\n%s\nwant\n%s", tc.name, after, before)
		}
	}
}

// writeLineThroughLinks: an AGENTS.md link inside the repository is followed, one
// that leads out is refused.
func writeLineThroughLinks(t *testing.T, root, outside string) {
	t.Helper()
	agents, claude := filepath.Join(root, agentsFile), filepath.Join(root, claudeFile)
	put(t, claude, "# Claude\n")
	link(t, claudeFile, agents)
	if _, err := WriteLine(root, "1.2.3"); err != nil {
		t.Fatal(err)
	}
	if got := text(t, claude); got != "# Claude\n\n"+testLine+"\n" {
		t.Errorf("CLAUDE.md behind the link = %q", got)
	}

	removeAll(t, agents)
	put(t, outside, testBlock)
	link(t, outside, agents)
	if _, err := WriteLine(root, "1.2.3"); err == nil || !strings.Contains(err.Error(), agentsFile) {
		t.Errorf("err = %v, want a refusal that names AGENTS.md", err)
	}
	if got := text(t, outside); got != testBlock {
		t.Errorf("the file outside changed to %q", got)
	}
}
