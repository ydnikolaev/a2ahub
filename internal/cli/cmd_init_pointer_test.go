// size: small
package cli_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/cli"
	"github.com/ydnikolaev/a2ahub/internal/surface"
	"github.com/ydnikolaev/a2ahub/skill"
)

const (
	initLine     = "a2ahub: adapted to 1.0.0; install: `a2a skill install`\n"
	initOldBlock = "<!-- a2ahub:pointer:start (managed by `a2a init --agents-pointer`) -->\n## a2ahub\nold text\n<!-- a2ahub:pointer:end -->\n"
)

// initHome is an empty home folder for one test, never the real one.
func initHome(t *testing.T) surface.Home {
	t.Helper()
	dir := t.TempDir()
	return surface.Home{UserDir: dir, Source: filepath.Join(dir, ".local", "share", "a2a", "skill", "a2ahub")}
}

// initFixture is one machine and one repository of `a2a init` tests.
type initFixture struct {
	home surface.Home
	root string
}

func newInitFixture(t *testing.T) initFixture {
	t.Helper()
	return initFixture{home: initHome(t), root: t.TempDir()}
}

func (f initFixture) path(rel string) string { return filepath.Join(f.root, filepath.FromSlash(rel)) }

func (f initFixture) homeLink() string {
	return filepath.Join(f.home.UserDir, ".agents", "skills", "a2ahub")
}

func (f initFixture) put(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// putOldCopy leaves the copy an install up to 0.27.5 made.
func (f initFixture) putOldCopy(t *testing.T) {
	t.Helper()
	tree, err := surface.LoadTree(skill.Files, "0.27.5")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := surface.Install(f.root, surface.OldCopyDir, tree, false); err != nil {
		t.Fatal(err)
	}
}

// run is `a2a init` with every skill step wired. It must exit 0: the skill steps
// never fail init.
func (f initFixture) run(t *testing.T, extra ...string) (stdout, stderr string) {
	t.Helper()
	cmd := cli.NewInitCommand(f.path(".a2a/config.yaml"))
	cmd.SkillFiles, cmd.Version = skill.Files, "1.0.0"
	cmd.Home, cmd.ProjectRoot = f.home, f.root
	io, out, errOut := newIO()
	args := append([]string{"--system", "axon", "--space", "https://example.invalid/org/space.git"}, extra...)
	if code := cmd.Run(context.Background(), args, io); code != 0 {
		t.Fatalf("init %v: exit %d, want 0; stderr=%s", extra, code, errOut.String())
	}
	return out.String(), errOut.String()
}

// text is the content of a file, or "(absent)".
func (f initFixture) text(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return "(absent)"
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func present(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// A bare `a2a init` sets up the machine and the repository, and a second run
// changes nothing. Each opt-out leaves its own part alone.
func TestInitInstallsMachineSkill(t *testing.T) {
	t.Parallel()

	t.Run("empty home and repository", func(t *testing.T) {
		t.Parallel()
		f := newInitFixture(t)
		for _, pass := range []string{"first run", "second run"} {
			f.run(t)
			if page := f.text(t, filepath.Join(f.homeLink(), "SKILL.md")); !strings.Contains(page, `version: "1.0.0"`) {
				t.Errorf("%s: the home link does not lead to the skill: %.100s", pass, page)
			}
			if got := f.text(t, f.path("AGENTS.md")); got != initLine {
				t.Errorf("%s: AGENTS.md = %q, want %q", pass, got, initLine)
			}
			if present(f.path(".a2ahub")) || present(f.path("CLAUDE.md")) || present(filepath.Join(f.home.UserDir, ".claude")) {
				t.Errorf("%s: init made a .a2ahub, a CLAUDE.md or a ~/.claude nobody asked for", pass)
			}
		}
	})

	for _, tc := range []struct {
		flag                                 string
		linked                               bool // the home link is there before init runs
		wantSource, wantLink, wantOld, wrote bool
	}{
		{"", false, true, true, false, true},
		{"--no-skill", false, false, false, true, true},
		{"--no-skill-link", false, true, false, true, true},
		{"--no-skill-link", true, true, true, false, true},
		{"--no-agents-pointer", false, true, true, false, false},
	} {
		name := "init " + tc.flag
		if tc.linked {
			name += " with an earlier link"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newInitFixture(t)
			f.putOldCopy(t)
			if tc.linked {
				tree, err := surface.LoadTree(skill.Files, "0.9.0")
				if err != nil {
					t.Fatal(err)
				}
				if err := f.home.InstallSource(tree); err != nil {
					t.Fatal(err)
				}
				f.home.InstallLinks(false)
			}
			var flags []string
			if tc.flag != "" {
				flags = []string{tc.flag}
			}
			f.run(t, flags...)
			for _, check := range []struct {
				what, path string
				want       bool
			}{
				{"the skill", f.home.Source, tc.wantSource},
				{"the home link", f.homeLink(), tc.wantLink},
				{"the old copy", f.path(surface.OldCopyDir), tc.wantOld},
				{"AGENTS.md", f.path("AGENTS.md"), tc.wrote},
			} {
				if got := present(check.path); got != check.want {
					t.Errorf("%s present = %v, want %v", check.what, got, check.want)
				}
			}
		})
	}
}

// The a2ahub line takes the place of the block earlier versions wrote, in
// AGENTS.md only, and the people's own text stays.
func TestInitReplacesTheBlock(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, agents, claude, wantAgents, wantClaude string }{
		{"own text is kept", "# Ours\nkeep me\n", "# Mine\n", "# Ours\nkeep me\n\n" + initLine, "# Mine\n"},
		{
			"blocks in both files", "# Ours\n\n" + initOldBlock + "\n## After\n", "# Mine\n\n" + initOldBlock,
			"# Ours\n\n" + initLine + "\n## After\n", "# Mine\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newInitFixture(t)
			f.put(t, f.path("AGENTS.md"), tc.agents)
			f.put(t, f.path("CLAUDE.md"), tc.claude)
			for _, pass := range []string{"first run", "second run"} {
				f.run(t)
				if got := f.text(t, f.path("AGENTS.md")); got != tc.wantAgents {
					t.Errorf("%s: AGENTS.md = %q, want %q", pass, got, tc.wantAgents)
				}
				if got := f.text(t, f.path("CLAUDE.md")); got != tc.wantClaude {
					t.Errorf("%s: CLAUDE.md = %q, want %q", pass, got, tc.wantClaude)
				}
			}
		})
	}
}

// Someone's own entry in a home folder stops the repository steps and never
// fails init, and a copy the repository records is refreshed and kept.
func TestInitKeepsWhatPeopleAskedFor(t *testing.T) {
	t.Parallel()

	t.Run("a foreign home entry", func(t *testing.T) {
		t.Parallel()
		f := newInitFixture(t)
		f.putOldCopy(t)
		f.put(t, filepath.Join(f.homeLink(), "SKILL.md"), "mine\n")
		if _, stderr := f.run(t); !strings.Contains(stderr, "not put there by a2ahub") {
			t.Errorf("stderr = %q, want the entry named", stderr)
		}
		if got := f.text(t, filepath.Join(f.homeLink(), "SKILL.md")); got != "mine\n" {
			t.Errorf("the foreign entry changed to %q", got)
		}
		if !present(f.path(surface.OldCopyDir)) || present(f.path("AGENTS.md")) {
			t.Error("the repository changed although the agents cannot reach the skill")
		}
	})

	t.Run("a recorded copy", func(t *testing.T) {
		t.Parallel()
		f := newInitFixture(t)
		f.putOldCopy(t)
		f.put(t, f.path(".a2a/config.yaml"), "system: axon\nspaces: []\nskill_dir: "+surface.OldCopyDir+"\n")
		f.run(t)
		if page := f.text(t, f.path(surface.OldCopyDir+"/SKILL.md")); !strings.Contains(page, `version: "1.0.0"`) {
			t.Errorf("the recorded copy was not refreshed: %.100s", page)
		}
		if cfg := f.text(t, f.path(".a2a/config.yaml")); !strings.Contains(cfg, "skill_dir: "+surface.OldCopyDir) {
			t.Errorf("init dropped skill_dir from the config: %s", cfg)
		}
	})
}
