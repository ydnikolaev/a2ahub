// size: small
package surface

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// testHome is the user home the cases of one test share, empty at first. The
// package takes its paths as values, so no test reads the real one.
func testHome(t *testing.T) Home {
	t.Helper()
	dir := testDir(t)
	return Home{UserDir: dir, Source: filepath.Join(dir, ".local", "share", "a2a", "skill", "a2ahub")}
}

func (h Home) entry(folder string) string {
	return filepath.Join(h.UserDir, folder, "skills", "a2ahub")
}

func installHome(t *testing.T, h Home, tree Tree) {
	t.Helper()
	if err := h.InstallSource(tree); err != nil {
		t.Fatalf("InstallSource: %v", err)
	}
	for _, link := range h.InstallLinks(false) {
		if link.Err != nil {
			t.Fatalf("InstallLinks: %v", link.Err)
		}
	}
}

func assertLeadsToSource(t *testing.T, h Home, entry string) {
	t.Helper()
	got, err := filepath.EvalSymlinks(entry)
	if err != nil {
		t.Errorf("%s does not resolve: %v", entry, err)
		return
	}
	want, err := filepath.EvalSymlinks(h.Source)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("%s resolves to %s, want %s", entry, got, want)
	}
	if dest, err := os.Readlink(entry); err != nil || filepath.IsAbs(dest) {
		t.Errorf("%s is the link %q (%v), want a relative one", entry, dest, err)
	}
}

// The cases run in order on one home: each starts from what the one before it
// left.
func TestHomeInstall(t *testing.T) {
	t.Parallel()
	h, tree := testHome(t), testTree(t, "1.2.3")

	t.Run("an empty home gets the source and one link", func(t *testing.T) {
		installHome(t, h, tree)
		source, err := filepath.EvalSymlinks(h.Source)
		if err != nil {
			t.Fatal(err)
		}
		for _, agent := range []string{".agents", ".claude", ".codex", ".gemini", ".cursor"} {
			if strings.Contains(source, string(filepath.Separator)+agent+string(filepath.Separator)) {
				t.Errorf("the source %s is under %s, where an agent would list it twice", source, agent)
			}
			if agent != ".agents" && exists(filepath.Join(h.UserDir, agent)) {
				t.Errorf("the install created ~/%s for an agent this user does not have", agent)
			}
		}
		if page := text(t, filepath.Join(h.Source, entryFile)); !strings.Contains(page, "metadata:\n  version: \"1.2.3\"\n") {
			t.Errorf("SKILL.md has no metadata.version 1.2.3:\n%s", page)
		}
		assertLeadsToSource(t, h, h.entry(".agents"))
		if !h.LinksReady() {
			t.Error("LinksReady is false after an install")
		}

		before := snapshot(t, h.UserDir)
		installHome(t, h, tree)
		if after := snapshot(t, h.UserDir); after != before {
			t.Errorf("the second run changed the home:\n%s\nwant\n%s", after, before)
		}
	})

	t.Run("a home with .claude gets both links", func(t *testing.T) {
		put(t, filepath.Join(h.UserDir, ".claude", "settings.json"), "{}\n")
		installHome(t, h, tree)
		assertLeadsToSource(t, h, h.entry(".agents"))
		assertLeadsToSource(t, h, h.entry(".claude"))
	})

	t.Run("a .claude kept as a link into another folder", func(t *testing.T) {
		removeAll(t, filepath.Join(h.UserDir, ".claude"))
		dotfiles := filepath.Join(h.UserDir, "work", "dotfiles", "claude")
		if err := os.MkdirAll(dotfiles, 0o755); err != nil {
			t.Fatal(err)
		}
		link(t, dotfiles, filepath.Join(h.UserDir, ".claude"))
		installHome(t, h, tree)
		assertLeadsToSource(t, h, h.entry(".claude"))
	})

	t.Run("what an earlier install left is replaced", func(t *testing.T) {
		removeAll(t, filepath.Join(h.UserDir, ".claude"))
		replaceEarlierEntries(t, h, tree)
	})
}

// replaceEarlierEntries puts each thing an earlier install may have left at the
// .claude entry of one home, and installs over it.
func replaceEarlierEntries(t *testing.T, h Home, tree Tree) {
	t.Helper()
	earlier := map[string]func(t *testing.T, h Home){
		"an older a2ahub link": func(t *testing.T, h Home) {
			old := filepath.Join(h.UserDir, "repo", ".a2ahub", "skill")
			put(t, filepath.Join(old, provenanceFile), string(tree.provenance()))
			link(t, old, h.entry(".claude"))
		},
		"a folder with the marker": func(t *testing.T, h Home) {
			put(t, filepath.Join(h.entry(".claude"), provenanceFile), string(tree.provenance()))
		},
		"a stub of an earlier copy": func(t *testing.T, h Home) {
			put(t, filepath.Join(h.entry(".claude"), entryFile), linkStub(".claude/skills", ".a2ahub/skill/SKILL.md", "", ""))
		},
		"a dangling link": func(t *testing.T, h Home) {
			link(t, "gone", h.entry(".claude"))
		},
		"an absolute link to the source": func(t *testing.T, h Home) {
			link(t, h.Source, h.entry(".claude"))
		},
	}
	for name, seed := range earlier {
		t.Run(name, func(t *testing.T) {
			// reason: serial, the cases share one home and the entry in it.
			removeAll(t, h.entry(".claude"))
			seed(t, h)
			installHome(t, h, tree)
			assertLeadsToSource(t, h, h.entry(".claude"))
			if left, _ := filepath.Glob(filepath.Join(h.UserDir, ".claude", "skills", tempPrefix+"*")); len(left) > 0 {
				t.Errorf("temporary entries stayed: %v", left)
			}
		})
	}
}

func TestHomeLinkForeign(t *testing.T) {
	t.Parallel()
	h, tree := testHome(t), testTree(t, "1.2.3")
	foreign := map[string]func(t *testing.T, h Home){
		"folder": func(t *testing.T, h Home) { put(t, filepath.Join(h.entry(".claude"), entryFile), "mine\n") },
		"file":   func(t *testing.T, h Home) { put(t, h.entry(".claude"), "mine\n") },
		"link": func(t *testing.T, h Home) {
			put(t, filepath.Join(h.UserDir, "mine", entryFile), "mine\n")
			link(t, filepath.Join(h.UserDir, "mine"), h.entry(".claude"))
		},
	}
	for name, seed := range foreign {
		t.Run(name, func(t *testing.T) {
			// reason: serial, the cases share one home and the entry in it.
			removeAll(t, h.entry(".claude"))
			seed(t, h)
			before := snapshot(t, filepath.Join(h.UserDir, ".claude"))
			if err := h.InstallSource(tree); err != nil {
				t.Fatal(err)
			}
			links := h.InstallLinks(false)
			if len(links) != 2 || links[0].Err != nil || !errors.Is(links[1].Err, ErrForeignTarget) {
				t.Fatalf("InstallLinks = %+v, want .agents linked and .claude refused", links)
			}
			if !strings.Contains(links[1].Err.Error(), h.entry(".claude")) {
				t.Errorf("the refusal %q does not name the path", links[1].Err)
			}
			if after := snapshot(t, filepath.Join(h.UserDir, ".claude")); after != before {
				t.Errorf("the refused entry changed:\n%s\nwant\n%s", after, before)
			}
			assertLeadsToSource(t, h, h.entry(".agents"))

			for _, link := range h.InstallLinks(true) {
				if link.Err != nil {
					t.Errorf("with force: %v", link.Err)
				}
			}
			assertLeadsToSource(t, h, h.entry(".claude"))
			if name == "link" && text(t, filepath.Join(h.UserDir, "mine", entryFile)) != "mine\n" {
				t.Error("force changed the folder the old link led to")
			}
		})
	}
}

// A system that refuses links (Windows without Developer Mode) gets the stub
// page, and the stub counts as leading to the source.
func TestHomeLinkStub(t *testing.T) {
	t.Parallel()
	h := testHome(t)
	h.symlink = func(string, string) error { return errors.New("links are not permitted") }
	tree := testTree(t, "1.2.3")
	installHome(t, h, tree)
	page := text(t, filepath.Join(h.entry(".agents"), entryFile))
	if !strings.Contains(page, linkMarkerTag) || !strings.Contains(page, filepath.Join(h.Source, entryFile)) {
		t.Errorf("the stub does not name the source:\n%s", page)
	}
	if !h.LinksReady() {
		t.Error("LinksReady is false for a stub that names the source")
	}
	before := snapshot(t, h.UserDir)
	installHome(t, h, tree)
	if after := snapshot(t, h.UserDir); after != before {
		t.Errorf("the second run changed the home:\n%s\nwant\n%s", after, before)
	}
}

func TestHomeSourceSwap(t *testing.T) {
	t.Parallel()
	h, tree := testHome(t), testTree(t, "1.0.1")
	installHome(t, h, testTree(t, "1.0.0"))
	parent := filepath.Dir(h.Source)
	stale, fresh := filepath.Join(parent, tempPrefix+"stale"), filepath.Join(parent, tempPrefix+"fresh")
	for _, dir := range []string{stale, fresh} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-2 * tempMaxAge)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}

	// Two processes that write the same tree at once both succeed.
	done := make(chan error, 2)
	for range 2 {
		go func() { done <- h.InstallSource(tree) }()
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Errorf("InstallSource beside another process: %v", err)
		}
	}
	if diff, err := Compare(parent, "a2ahub", tree); err != nil || diff.Count() != 0 {
		t.Errorf("the source after both writes: %+v, %v", diff, err)
	}
	if exists(stale) {
		t.Error("a temporary folder older than an hour stayed")
	}
	if !exists(fresh) {
		t.Error("the write removed a temporary folder another process may be filling")
	}

	// A file changed under an equal digest line is repaired by an install.
	put(t, filepath.Join(h.Source, entryFile), "edited\n")
	if err := h.InstallSource(tree); err != nil {
		t.Fatal(err)
	}
	if diff, err := Compare(parent, "a2ahub", tree); err != nil || diff.Count() != 0 {
		t.Errorf("the source after a repair: %+v, %v", diff, err)
	}
}
