// size: small
package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/surface"
	"github.com/ydnikolaev/a2ahub/skill"
)

// skillHost is the machine the cases of one test share: an empty home and a
// current folder that is not set up for a2ahub. It moves the process there, so
// its tests are serial.
type skillHost struct{ home, repo, source string }

func newSkillHost(t *testing.T) skillHost {
	t.Helper()
	home := filepath.Join(testRoot, t.Name())
	t.Cleanup(func() { _ = os.RemoveAll(home) }) // reason: best effort, testRoot goes at exit
	h := skillHost{home: home, repo: filepath.Join(home, "work", "repo")}
	if err := os.MkdirAll(h.repo, 0o755); err != nil {
		t.Fatal(err)
	}
	h.source = filepath.Join(h.home, ".local", "share", "a2a", "skill", "a2ahub")
	t.Setenv("HOME", h.home)
	t.Chdir(h.repo)
	return h
}

func (h skillHost) agentsLink() string {
	return filepath.Join(h.home, ".agents", "skills", "a2ahub")
}

// as runs one a2a command line as a binary of the given version.
func (h skillHost) as(t *testing.T, binary string, args ...string) (int, string, string) {
	t.Helper()
	before := version
	version = binary
	defer func() { version = before }()
	var out, errOut bytes.Buffer
	code := run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func (h skillHost) mustRun(t *testing.T, binary string, args ...string) string {
	t.Helper()
	code, out, errOut := h.as(t, binary, args...)
	if code != 0 {
		t.Fatalf("a2a %s as %s: exit %d; stderr=%s", strings.Join(args, " "), binary, code, errOut)
	}
	return out
}

func putHostFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// hostFile is the content of path, or "" when it is not there.
func hostFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(data)
}

var skillVersionLine = regexp.MustCompile(`(?m)^  version: "(.*)"$`)

// skillVersion is metadata.version of an installed skill, or "" for none.
func skillVersion(t *testing.T, folder string) string {
	t.Helper()
	match := skillVersionLine.FindStringSubmatch(hostFile(t, filepath.Join(folder, "SKILL.md")))
	if match == nil {
		return ""
	}
	return match[1]
}

// Every verb but the silent ones brings the machine's skill to the running
// binary, whatever put the binary there. The cases run in order on one machine:
// each starts from the skill the one before it left.
func TestRunRefreshesSkillHome(t *testing.T) {
	// reason: serial, the test sets HOME, the current folder and the build version.
	h := newSkillHost(t)
	h.mustRun(t, "1.0.0", "skill", "install")
	page, marker := filepath.Join(h.source, "SKILL.md"), filepath.Join(h.source, "PROVENANCE.md")
	remove := func(t *testing.T, folder string) {
		if err := os.RemoveAll(folder); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name   string
		seed   func(t *testing.T)
		binary string
		line   string
		want   string
	}{
		// --sample: a plain statusline starts os.Executable() as a detached sync,
		// and here that is this test binary.
		{"statusline stays fast", nil, "1.0.1", "statusline --sample", "1.0.0"},
		{"a development build", nil, "dev", "version", "1.0.0"},
		{"a newer binary", nil, "1.0.1", "version", "1.0.1"},
		{"the skill folder went missing", func(t *testing.T) { remove(t, h.source) }, "1.0.1", "version", "1.0.1"},
		{"the same version with another tree", func(t *testing.T) {
			const digest = "<!-- a2ahub-skill-tree: "
			putHostFile(t, page, "another build's page\n")
			putHostFile(t, marker, strings.Replace(hostFile(t, marker), digest, digest+"0", 1))
		}, "1.0.1", "version", "1.0.1"},
		{"the skill was never installed", func(t *testing.T) { remove(t, filepath.Dir(h.source)) }, "1.0.2", "version", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.seed != nil {
				tc.seed(t)
			}
			_, _, _ = h.as(t, tc.binary, strings.Fields(tc.line)...) // reason: the case is about the skill, not about the verb's own exit
			if got := skillVersion(t, h.source); got != tc.want {
				t.Errorf("metadata.version = %q, want %q", got, tc.want)
			}
		})
	}
	// A detached sync claims its lease in the current folder before it starts.
	if entries, err := os.ReadDir(h.repo); err != nil || len(entries) != 0 {
		t.Errorf("the folder holds %v, %v, want nothing: a case started a detached sync", entries, err)
	}
}

// seedRepository sets the current folder up as 0.27.5 left a repository and
// returns the path of its copy.
func (h skillHost) seedRepository(t *testing.T) string {
	t.Helper()
	putHostFile(t, filepath.Join(h.repo, ".a2a", "config.yaml"), "system: axon\nspaces: []\n")
	putHostFile(t, filepath.Join(h.repo, "AGENTS.md"),
		"# Ours\n\n<!-- a2ahub:pointer:start -->\nold text\n<!-- a2ahub:pointer:end -->\n")
	tree, err := surface.LoadTree(skill.Files, "0.27.5")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := surface.Install(h.repo, surface.OldCopyDir, tree, false); err != nil {
		t.Fatal(err)
	}
	for _, s := range surface.Registry() {
		if _, err := surface.Link(h.repo, s, surface.OldCopyDir, false); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(h.repo, surface.OldCopyDir)
}

// `a2a skill install` in process: the machine, the repository and the exit code
// together. The cases run in order on one machine.
func TestSkillInstallOnHost(t *testing.T) {
	// reason: serial, the test sets HOME, the current folder and the build version.
	h := newSkillHost(t)
	t.Run("a folder that is no repository", func(t *testing.T) {
		h.mustRun(t, "1.0.1", "skill", "install")
		if entries, err := os.ReadDir(h.repo); err != nil || len(entries) != 0 {
			t.Errorf("the folder holds %v, %v, want nothing", entries, err)
		}
		if got := skillVersion(t, h.agentsLink()); got != "1.0.1" {
			t.Errorf("the home link does not lead to the skill: version %q", got)
		}
	})

	copyDir := h.seedRepository(t)
	t.Run("a foreign home entry", func(t *testing.T) {
		if err := os.RemoveAll(h.agentsLink()); err != nil {
			t.Fatal(err)
		}
		putHostFile(t, filepath.Join(h.agentsLink(), "SKILL.md"), "mine\n")
		if code, _, errOut := h.as(t, "1.0.1", "skill", "install"); code != 1 {
			t.Errorf("exit %d, want 1; stderr=%s", code, errOut)
		}
		if got := skillVersion(t, copyDir); got != "0.27.5" {
			t.Errorf("the repository copy has version %q, want it kept at 0.27.5", got)
		}
		if got := hostFile(t, filepath.Join(h.agentsLink(), "SKILL.md")); got != "mine\n" {
			t.Errorf("the foreign entry changed to %q", got)
		}
	})

	t.Run("a seeded repository", func(t *testing.T) {
		if err := os.RemoveAll(h.agentsLink()); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(h.home, ".claude"), 0o755); err != nil {
			t.Fatal(err)
		}
		h.mustRun(t, "1.0.2", "skill", "install")
		h.assertMoved(t, "1.0.2")
	})
}

// assertMoved checks that the skill of binary stands on the machine, and that
// the repository keeps nothing of 0.27.5 but the line.
func (h skillHost) assertMoved(t *testing.T, binary string) {
	t.Helper()
	stamp := strings.Fields(h.mustRun(t, binary, "--version"))
	if len(stamp) < 2 || skillVersion(t, h.source) != stamp[1] {
		t.Errorf("metadata.version = %q, want the second word of %q", skillVersion(t, h.source), stamp)
	}
	for _, folder := range []string{".agents", ".claude"} {
		if got := skillVersion(t, filepath.Join(h.home, folder, "skills", "a2ahub")); got != binary {
			t.Errorf("~/%s does not lead to the skill: version %q", folder, got)
		}
	}
	if _, err := os.Lstat(filepath.Join(h.repo, ".a2ahub")); !os.IsNotExist(err) {
		t.Errorf(".a2ahub is still in the repository: %v", err)
	}
	for _, s := range surface.Registry() {
		if _, err := os.Lstat(filepath.Join(h.repo, s.SkillsHome, "a2ahub")); !os.IsNotExist(err) {
			t.Errorf("%s still holds a link: %v", s.SkillsHome, err)
		}
	}
	if got, want := hostFile(t, "AGENTS.md"), "# Ours\n\na2ahub: adapted to "+binary+"; install: `a2a skill install`\n"; got != want {
		t.Errorf("AGENTS.md = %q, want %q", got, want)
	}
}
