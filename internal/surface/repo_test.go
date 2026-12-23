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

func TestCleanRepo(t *testing.T) {
	t.Parallel()

	t.Run("the copy and its four links go, the rest stays", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		put(t, filepath.Join(root, ".gitignore"), "node_modules/\n.a2ahub/\n")
		put(t, filepath.Join(root, ".claude", "skills", "other", entryFile), "neighbour\n")
		before := snapshot(t, root)
		seedCopy(t, root)
		link(t, "../../.a2ahub/skill", filepath.Join(root, ".claude", "skills", "a2ahub"))
		link(t, filepath.Join(root, ".a2ahub", "skill"), filepath.Join(root, ".codex", "skills", "a2ahub"))
		link(t, "../../.claude/skills/a2ahub", filepath.Join(root, ".agents", "skills", "a2ahub"))
		put(t, filepath.Join(root, ".dsh", "skills", "a2ahub", entryFile), linkStub(".dsh/skills", ".a2ahub/skill/SKILL.md", "", ""))
		if !HasEarlierInstall(root) {
			t.Error("HasEarlierInstall is false in a repository with a copy")
		}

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
		if removed, err := CleanRepo(root, ""); err != nil || len(removed) != 0 {
			t.Errorf("the second run = %v, %v, want nothing removed", removed, err)
		}
	})

	t.Run("what a2ahub did not install stays", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		put(t, filepath.Join(root, ".a2ahub", "skill", entryFile), "no marker\n")
		put(t, filepath.Join(root, "skill", "a2ahub", entryFile), "the source\n")
		link(t, "../../skill/a2ahub", filepath.Join(root, ".claude", "skills", "a2ahub"))
		put(t, filepath.Join(root, ".agents", "skills", "a2ahub", entryFile), "mine\n")
		before := snapshot(t, root)
		if removed, err := CleanRepo(root, ""); err != nil || len(removed) != 0 {
			t.Errorf("CleanRepo = %v, %v, want nothing removed", removed, err)
		}
		if after := snapshot(t, root); after != before {
			t.Errorf("the clean-up changed:\n%s\nwant\n%s", after, before)
		}
	})

	t.Run("a file beside the copy keeps .a2ahub", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		seedCopy(t, root)
		put(t, filepath.Join(root, ".a2ahub", "notes.md"), "mine\n")
		if _, err := CleanRepo(root, ""); err != nil {
			t.Fatal(err)
		}
		if exists(filepath.Join(root, ".a2ahub", "skill")) || !exists(filepath.Join(root, ".a2ahub", "notes.md")) {
			t.Error("want the copy gone and notes.md kept")
		}
	})

	t.Run("a recorded copy keeps itself and its links", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		seedCopy(t, root)
		link(t, "../../.a2ahub/skill", filepath.Join(root, ".claude", "skills", "a2ahub"))
		before := snapshot(t, root)
		if removed, err := CleanRepo(root, OldCopyDir); err != nil || len(removed) != 0 {
			t.Errorf("CleanRepo = %v, %v, want nothing removed", removed, err)
		}
		if after := snapshot(t, root); after != before {
			t.Errorf("the clean-up changed:\n%s\nwant\n%s", after, before)
		}
	})

	t.Run("a stub for a copy recorded elsewhere stays", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		stub := filepath.Join(root, ".claude", "skills", "a2ahub", entryFile)
		put(t, stub, linkStub(".claude/skills", "docs/a2a/SKILL.md", "", ""))
		if _, err := CleanRepo(root, "docs/a2a"); err != nil || !exists(stub) {
			t.Errorf("the stub of the recorded copy is gone (err %v)", err)
		}
	})

	t.Run("a .a2ahub that leads out is refused", func(t *testing.T) {
		t.Parallel()
		root, outside := t.TempDir(), t.TempDir()
		if _, err := Install(outside, "skill", testTree(t, "0.27.5"), false); err != nil {
			t.Fatal(err)
		}
		before := snapshot(t, outside)
		link(t, outside, filepath.Join(root, ".a2ahub"))
		link(t, "../../.a2ahub/skill", filepath.Join(root, ".claude", "skills", "a2ahub"))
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
	})
}

// repoLineShape is REQ-6's pattern: what a reader of the line may rely on.
var repoLineShape = regexp.MustCompile("(?m)^(- )?a2ahub: adapted to [0-9]+\\.[0-9]+\\.[0-9]+; install: `a2a [^`]+`\r?$")

func TestWriteLine(t *testing.T) {
	t.Parallel()
	const line = "a2ahub: adapted to 1.2.3; install: `a2a skill install`"
	const old = "a2ahub: adapted to 1.0.0; install: `a2a skill install`"
	const missing = "\x00"
	cases := []struct{ name, start, want string }{
		{"a block alone", testBlock, line + "\n"},
		{"a block with text around it", "# Agents\n\n" + testBlock + "\n## Rules\n", "# Agents\n\n" + line + "\n\n## Rules\n"},
		{"an old line", "# Agents\n\n" + old + "\nafter\n", "# Agents\n\n" + line + "\nafter\n"},
		{"an old line in a list", "- devkit: adapted\n- " + old + "\n- other\n", "- devkit: adapted\n- " + line + "\n- other\n"},
		{"two lines", "- " + old + "\ntext\n" + old + "\n", "- " + line + "\ntext\n"},
		{"a block and a line", old + "\n\n" + testBlock, "\n" + line + "\n"},
		{"no line", "# Agents\n", "# Agents\n\n" + line + "\n"},
		{"no line and no newline at the end", "# Agents", "# Agents\n\n" + line + "\n"},
		{"no line after a blank one", "# Agents\n\n", "# Agents\n\n" + line + "\n"},
		{"an old line with no newline at the end", "# Agents\n" + old, "# Agents\n" + line},
		{"no file", missing, line + "\n"},
		{"an empty file", "", line + "\n"},
		{"a block with CRLF", "# Agents\r\n\r\n" + strings.ReplaceAll(testBlock, "\n", "\r\n") + "end\r\n", "# Agents\r\n\r\n" + line + "\r\nend\r\n"},
		{"no line with CRLF", "# Agents\r\n", "# Agents\r\n\r\n" + line + "\r\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			agents := filepath.Join(root, agentsFile)
			if tc.start != missing {
				put(t, agents, tc.start)
			}
			if changed, err := WriteLine(root, "1.2.3"); err != nil || strings.Join(changed, " ") != agentsFile {
				t.Fatalf("WriteLine = %v, %v, want AGENTS.md changed", changed, err)
			}
			got := text(t, agents)
			if got != tc.want {
				t.Errorf("AGENTS.md = %q, want %q", got, tc.want)
			}
			if n := len(repoLineShape.FindAllString(got, -1)); n != 1 {
				t.Errorf("%d lines match the agreed shape, want 1", n)
			}
			if !HasEarlierInstall(root) {
				t.Error("HasEarlierInstall does not see the line")
			}
			if changed, err := WriteLine(root, "1.2.3"); err != nil || len(changed) != 0 || text(t, agents) != got {
				t.Errorf("the second run = %v, %v, want nothing changed", changed, err)
			}
		})
	}

	for name, start := range map[string]string{
		"a start marker alone":                 "# Agents\n\n<!-- a2ahub:pointer:start -->\nold text\n",
		"a second start before the end marker": "<!-- a2ahub:pointer:start -->\nmine\n" + testBlock,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			put(t, filepath.Join(root, agentsFile), start)
			_, err := WriteLine(root, "1.2.3")
			if !errors.Is(err, ErrOpenBlock) || !strings.Contains(err.Error(), agentsFile) {
				t.Errorf("err = %v, want ErrOpenBlock naming AGENTS.md", err)
			}
			if got := text(t, filepath.Join(root, agentsFile)); got != start {
				t.Errorf("AGENTS.md changed to %q", got)
			}
		})
	}

	t.Run("CLAUDE.md loses its block and gains no line", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		put(t, filepath.Join(root, claudeFile), "# Claude\n\n"+testBlock)
		if _, err := WriteLine(root, "1.2.3"); err != nil {
			t.Fatal(err)
		}
		if got := text(t, filepath.Join(root, claudeFile)); got != "# Claude\n" {
			t.Errorf("CLAUDE.md = %q, want the text without the block", got)
		}
	})

	t.Run("a development build writes nothing", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		put(t, filepath.Join(root, agentsFile), testBlock)
		put(t, filepath.Join(root, claudeFile), testBlock)
		before := snapshot(t, root)
		if _, err := WriteLine(root, "dev"); !errors.Is(err, ErrNotRelease) {
			t.Errorf("err = %v, want ErrNotRelease", err)
		}
		if after := snapshot(t, root); after != before {
			t.Errorf("a development build changed:\n%s\nwant\n%s", after, before)
		}
	})

	t.Run("a link inside the repository is followed, one that leads out is refused", func(t *testing.T) {
		t.Parallel()
		root, outside := t.TempDir(), filepath.Join(t.TempDir(), "shared.md")
		put(t, filepath.Join(root, claudeFile), "# Claude\n")
		link(t, claudeFile, filepath.Join(root, agentsFile))
		if _, err := WriteLine(root, "1.2.3"); err != nil {
			t.Fatal(err)
		}
		if got := text(t, filepath.Join(root, claudeFile)); got != "# Claude\n\n"+line+"\n" {
			t.Errorf("CLAUDE.md behind the link = %q", got)
		}

		root = t.TempDir()
		put(t, outside, testBlock)
		link(t, outside, filepath.Join(root, agentsFile))
		if _, err := WriteLine(root, "1.2.3"); err == nil || !strings.Contains(err.Error(), agentsFile) {
			t.Errorf("err = %v, want a refusal that names AGENTS.md", err)
		}
		if got := text(t, outside); got != testBlock {
			t.Errorf("the file outside changed to %q", got)
		}
	})
}
