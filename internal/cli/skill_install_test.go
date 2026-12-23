// size: small
package cli

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/space"
	"github.com/ydnikolaev/a2ahub/internal/surface"
	"github.com/ydnikolaev/a2ahub/skill"
)

// The marker file of an install, written out here as installs up to 0.27.5 left
// it: those copies are on people's disks, so the text is a contract.
const (
	skillProvenanceFile = "PROVENANCE.md"
	skillProvenanceTag  = "<!-- a2ahub-skill-install -->"
)

func skillProvenance(version string) string {
	return skillProvenanceTag + "\n" +
		"# a2ahub skill — installed artifact\n\n" +
		"Written by `a2a skill install` / `a2a init` (a2a " + version + ").\n" +
		"Source: github.com/ydnikolaev/a2ahub — skill/a2ahub/.\n"
}

// testSkillHome is the home folder of one test in testRoot, empty at first and
// never the real one. Every call in one test gives the same folder.
func testSkillHome(t *testing.T) surface.Home {
	t.Helper()
	dir := filepath.Join(testRoot, t.Name())
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) }) // reason: best effort, testRoot goes at exit
	return surface.Home{UserDir: dir, Source: filepath.Join(dir, ".local", "share", "a2a", "skill", "a2ahub")}
}

// seedSkillProject writes a project config under root that records skillDir ("" for
// none) and returns its path.
func seedSkillProject(t *testing.T, root, skillDir string) string {
	t.Helper()
	text := "system: test\nspaces: []\n"
	if skillDir != "" {
		text += "skill_dir: " + skillDir + "\n"
	}
	path := filepath.Join(root, ".a2a", "config.yaml")
	putSkillFile(t, path, text)
	return path
}

func putSkillFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readSkillFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func loadSkillTree(t *testing.T, version string) surface.Tree {
	t.Helper()
	tree, err := surface.LoadTree(skill.Files, version)
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

// mustInstallSkillTree installs the embedded skill, stamped with version, into
// the folder target.
func mustInstallSkillTree(t *testing.T, target, version string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := surface.Install(filepath.Dir(target), filepath.Base(target), loadSkillTree(t, version), false); err != nil {
		t.Fatalf("install the skill: %v", err)
	}
}

// assertSkillTree checks that target holds the embedded skill of version, no
// file more or less.
func assertSkillTree(t *testing.T, target, version string) {
	t.Helper()
	diff, err := surface.Compare(filepath.Dir(target), filepath.Base(target), loadSkillTree(t, version))
	if err != nil || diff.Undecidable != "" || diff.Count() != 0 {
		t.Fatalf("%s does not hold the embedded skill: %+v, %v", target, diff, err)
	}
}

// skillFixture is a repository of `a2a skill` tests on a machine the cases of one
// test share.
type skillFixture struct {
	home    surface.Home
	root    string
	version string
	files   fs.FS
}

func newSkillFixture(t *testing.T, home surface.Home, version, skillDir string) skillFixture {
	t.Helper()
	root := filepath.Join(home.UserDir, "work", filepath.Base(t.Name()))
	f := skillFixture{home: home, root: root, version: version, files: skill.Files}
	seedSkillProject(t, f.root, skillDir)
	return f
}

func (f skillFixture) path(rel string) string { return filepath.Join(f.root, filepath.FromSlash(rel)) }

func (f skillFixture) run(args ...string) (int, string, string) {
	cmd := NewSkillCommand(f.files, f.version)
	cmd.Home, cmd.ProjectRoot = f.home, f.root
	cmd.ProjectConfigPath = f.path(".a2a/config.yaml")
	var out, errOut strings.Builder
	code := cmd.Run(context.Background(), args, IO{Stdout: &out, Stderr: &errOut})
	return code, out.String(), errOut.String()
}

func (f skillFixture) mustRun(t *testing.T, args ...string) string {
	t.Helper()
	code, out, errOut := f.run(args...)
	if code != 0 {
		t.Fatalf("a2a skill %s: exit %d; stdout=%s stderr=%s", strings.Join(args, " "), code, out, errOut)
	}
	return out
}

func gone(path string) bool {
	_, err := os.Lstat(path)
	return os.IsNotExist(err)
}

// A repository that asked for a copy keeps it: at any path, the old default
// included, and every install brings it up to date.
func TestSkillInstallRecordedCopy(t *testing.T) {
	t.Parallel()
	home := testSkillHome(t) // the cases share this machine, so they are serial

	t.Run("--dir records the path and a plain install refreshes the copy", func(t *testing.T) {
		f := newSkillFixture(t, home, "1.0.1", "")
		f.mustRun(t, "install", "--dir", "docs/a2a")
		cfg, err := space.LoadProjectConfig(f.path(".a2a/config.yaml"))
		if err != nil || cfg.SkillDir != "docs/a2a" {
			t.Fatalf("skill_dir = %q, %v, want docs/a2a", cfg.SkillDir, err)
		}
		putSkillFile(t, f.path("docs/a2a/SKILL.md"), "stale\n")
		putSkillFile(t, f.path("docs/a2a/reference/dropped.md"), "stale\n")
		f.mustRun(t, "install")
		assertSkillTree(t, f.path("docs/a2a"), "1.0.1")
	})

	t.Run("a recorded copy at the old path keeps its links", func(t *testing.T) {
		f := newSkillFixture(t, home, "1.0.1", surface.OldCopyDir)
		mustInstallSkillTree(t, f.path(surface.OldCopyDir), "1.0.0")
		claude, _ := surface.ByID("claude")
		if _, err := surface.Link(f.root, claude, surface.OldCopyDir, false); err != nil {
			t.Fatal(err)
		}
		f.mustRun(t, "install")
		assertSkillTree(t, f.path(surface.OldCopyDir), "1.0.1")
		if page := readSkillFile(t, f.path(".claude/skills/a2ahub/SKILL.md")); !strings.Contains(page, `version: "1.0.1"`) {
			t.Errorf("the repository's link no longer leads to its copy: %.200s", page)
		}
	})

	t.Run("--refresh leaves the rest of the repository alone", func(t *testing.T) {
		f := newSkillFixture(t, home, "1.0.1", "docs/a2a")
		const agents = "# Ours\n\n<!-- a2ahub:pointer:start -->\nold\n<!-- a2ahub:pointer:end -->\n"
		putSkillFile(t, f.path("AGENTS.md"), agents)
		mustInstallSkillTree(t, f.path(surface.OldCopyDir), "1.0.0")
		f.mustRun(t, "install", "--refresh")
		if got := readSkillFile(t, f.path("AGENTS.md")); got != agents {
			t.Errorf("AGENTS.md changed to %q", got)
		}
		assertSkillTree(t, f.path(surface.OldCopyDir), "1.0.0")
		assertSkillTree(t, f.path("docs/a2a"), "1.0.1")
		assertSkillTree(t, f.home.Source, "1.0.1")
	})
}

// A plain install moves a repository off the old copy, and a second one has
// nothing left to do.
func TestSkillInstallMovesTheRepository(t *testing.T) {
	t.Parallel()
	f := newSkillFixture(t, testSkillHome(t), "1.0.1", "")
	mustInstallSkillTree(t, f.path(surface.OldCopyDir), "1.0.0")
	out := f.mustRun(t, "install")
	if !strings.Contains(out, "commit these changes") || !strings.Contains(out, "removed "+surface.OldCopyDir) {
		t.Errorf("stdout = %q, want what was removed and the word to commit it", out)
	}
	if !gone(f.path(surface.OldCopyDir)) {
		t.Error("the old copy is still there")
	}
	agents := readSkillFile(t, f.path("AGENTS.md"))
	if !strings.Contains(agents, "1.0.1") {
		t.Errorf("AGENTS.md = %q, want the a2ahub line", agents)
	}
	if out = f.mustRun(t, "install"); strings.Contains(out, "commit") {
		t.Errorf("a second install says the repository changed: %q", out)
	}
	if got := readSkillFile(t, f.path("AGENTS.md")); got != agents {
		t.Errorf("a second install changed AGENTS.md to %q", got)
	}
}

// The repository steps wait for a config that can be read, for the links, and
// for a folder that is set up for a2ahub.
func TestSkillInstallLeavesTheRepositoryAlone(t *testing.T) {
	t.Parallel()
	home := testSkillHome(t) // the cases share this machine, so they are serial
	for _, tc := range []struct {
		name   string
		seed   func(t *testing.T, f *skillFixture)
		code   int
		reason string
	}{
		{"an unreadable config", func(t *testing.T, f *skillFixture) {
			putSkillFile(t, f.path(".a2a/config.yaml"), "system: [\n")
			mustInstallSkillTree(t, f.path(surface.OldCopyDir), "1.0.0")
		}, 1, "its config cannot be read"},
		{"a folder that is not set up", func(t *testing.T, f *skillFixture) {
			if err := os.RemoveAll(f.path(".a2a")); err != nil {
				t.Fatal(err)
			}
		}, 0, "not set up for a2ahub"},
		{"no home folder", func(t *testing.T, f *skillFixture) {
			mustInstallSkillTree(t, f.path(surface.OldCopyDir), "1.0.0")
			f.home = surface.Home{}
		}, 1, "cannot find your home folder"},
		{"a foreign entry in the home folder", func(t *testing.T, f *skillFixture) {
			entry := filepath.Join(f.home.UserDir, ".agents", "skills", "a2ahub")
			if err := os.RemoveAll(entry); err != nil { // the link an earlier case made
				t.Fatal(err)
			}
			putSkillFile(t, filepath.Join(entry, "SKILL.md"), "mine\n")
			mustInstallSkillTree(t, f.path(surface.OldCopyDir), "1.0.0")
		}, 1, "not put there by a2ahub"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSkillFixture(t, home, "1.0.1", "")
			tc.seed(t, &f)
			hadCopy := !gone(f.path(surface.OldCopyDir))
			code, out, errOut := f.run("install")
			if code != tc.code || !strings.Contains(out+errOut, tc.reason) {
				t.Errorf("exit %d, want %d with %q; stdout=%s stderr=%s", code, tc.code, tc.reason, out, errOut)
			}
			if !gone(f.path("AGENTS.md")) {
				t.Error("AGENTS.md was written")
			}
			if hadCopy && gone(f.path(surface.OldCopyDir)) {
				t.Error("the old copy was removed")
			}
		})
	}
}

// A failed record of --dir ends the run before the clean-up, which would remove
// the copy the repository just asked for.
func TestSkillInstallKeepsACopyItCouldNotRecord(t *testing.T) {
	t.Parallel()
	f := newSkillFixture(t, testSkillHome(t), "1.0.1", "")
	cmd := NewSkillCommand(f.files, f.version)
	cmd.Home, cmd.ProjectRoot, cmd.ProjectConfigPath = f.home, f.root, f.path(".a2a/config.yaml")
	cmd.writeFile = func(string, []byte, os.FileMode) error { return fs.ErrPermission }
	var out, errOut strings.Builder
	code := cmd.Run(context.Background(), []string{"install", "--dir", surface.OldCopyDir}, IO{Stdout: &out, Stderr: &errOut})
	if code != 1 || !strings.Contains(errOut.String(), "store custom --dir") {
		t.Errorf("exit %d, stderr %q, want 1 and the failed record", code, errOut.String())
	}
	assertSkillTree(t, f.path(surface.OldCopyDir), "1.0.1")
}
