package cli_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/cli"
)

// wantGrammarRefusal is the shape of the refusal fb-20261110-732823 asks for:
// it names the offending id, the grammar, and why (artifact ids cannot be
// minted from any other).
func wantGrammarRefusal(t *testing.T, stderr, system string) {
	t.Helper()
	for _, frag := range []string{
		`"` + system + `"`,
		"lowercase letters and digits only, no hyphen",
		"^[a-z0-9]+$",
		"artifact ids cannot be minted",
	} {
		if !strings.Contains(stderr, frag) {
			t.Errorf("stderr = %q, want it to contain %q", stderr, frag)
		}
	}
}

// TestSpaceJoinRefusesASystemThatCannotMintArtifactIDs: a hyphenated system id
// passes the manifest grammar but every `a2a new` from it would fail, so join
// refuses before it writes anything (fb-20261110-732823).
func TestSpaceJoinRefusesASystemThatCannotMintArtifactIDs(t *testing.T) {
	t.Parallel()
	for _, system := range []string{"my-project", "a-b-c", "Bill ing", "UPPER", "under_score"} {
		t.Run(system, func(t *testing.T) {
			t.Parallel()
			funnel := &fakeSubmitFunnel{}
			cmd := joinCommand(t, joinTemplateManifest(t, "acme"), funnel)
			cmd.OwnSystem = system
			code, stdout, stderr := runSpace(t, cmd, "join")
			if code != 1 {
				t.Fatalf("code = %d, want 1; stdout=%q stderr=%q", code, stdout, stderr)
			}
			wantGrammarRefusal(t, stderr, system)
			if got := strings.Count(strings.TrimSpace(stderr), "\n"); got != 0 {
				t.Errorf("stderr = %q, want exactly one line", stderr)
			}
			if len(funnel.calls) != 0 {
				t.Errorf("a refused join reached the funnel %d time(s)", len(funnel.calls))
			}
		})
	}
}

// TestSpaceJoinAcceptsAHyphenFreeSystem is the other side of the guard: the
// new check does not refuse an id artifact ids can be minted from.
func TestSpaceJoinAcceptsAHyphenFreeSystem(t *testing.T) {
	t.Parallel()
	for _, system := range []string{"myproject", "billing2", "7up"} {
		t.Run(system, func(t *testing.T) {
			t.Parallel()
			funnel := &fakeSubmitFunnel{}
			cmd := joinCommand(t, joinTemplateManifest(t, "acme"), funnel)
			cmd.OwnSystem = system
			code, stdout, stderr := runSpace(t, cmd, "join", "--approve")
			if code != 0 || len(funnel.calls) != 1 {
				t.Fatalf("code = %d calls = %d; stdout=%q stderr=%q", code, len(funnel.calls), stdout, stderr)
			}
		})
	}
}

// TestSpaceRenameSystemRefusesAHyphenatedNewID: the NEW id must be able to
// mint artifact ids, so a hyphenated one is refused with the grammar named and
// nothing written (fb-20261110-732823).
func TestSpaceRenameSystemRefusesAHyphenatedNewID(t *testing.T) {
	t.Parallel()
	for _, newID := range []string{"pay-ments", "my-project"} {
		t.Run(newID, func(t *testing.T) {
			t.Parallel()
			f := renameSystemCommand(t, leaveManifest(t, "gates: autonomous", renameSystemRows), true)
			before, _ := os.ReadFile(f.configPath)
			code, stdout, stderr := runSpace(t, f.SpaceCommand, "rename-system", "billing", newID)
			if code != 1 {
				t.Fatalf("code = %d, want 1; stdout=%q stderr=%q", code, stdout, stderr)
			}
			wantGrammarRefusalRename(t, stderr, newID)
			if len(f.funnel.calls) != 0 {
				t.Fatalf("a write reached the funnel: %+v", f.funnel.calls)
			}
			if after, _ := os.ReadFile(f.configPath); string(after) != string(before) {
				t.Fatalf("a refused rename changed the config:\n%s", after)
			}
		})
	}
}

// wantGrammarRefusalRename: rename-system words the refusal through the shared
// Refusal shape (attempted / found / next step), so it is asserted by its parts.
func wantGrammarRefusalRename(t *testing.T, stderr, newID string) {
	t.Helper()
	for _, frag := range []string{
		`"` + newID + `" is not a system id`,
		"lowercase letters and digits only, no hyphen",
		"artifact ids cannot be minted",
		"mysystem",
	} {
		if !strings.Contains(stderr, frag) {
			t.Errorf("stderr = %q, want it to contain %q", stderr, frag)
		}
	}
}

// TestSpaceRenameSystemRenamesAHyphenatedOldIDToAValidOne is the reporter's way
// out: the OLD side stays permissive, so `my-project` -> `myproject` lands.
func TestSpaceRenameSystemRenamesAHyphenatedOldIDToAValidOne(t *testing.T) {
	t.Parallel()
	rows := strings.ReplaceAll(renameSystemRows, "billing", "my-project")
	f := renameSystemCommand(t, leaveManifest(t, "gates: autonomous", rows), false)
	f.OwnSystem = "my-project"
	code, stdout, stderr := runSpace(t, f.SpaceCommand, "rename-system", "my-project", "myproject")
	if code != 0 {
		t.Fatalf("code = %d; stdout=%q stderr=%q", code, stdout, stderr)
	}
	if len(f.funnel.calls) != 1 || f.funnel.calls[0].System != "myproject" {
		t.Fatalf("funnel calls = %+v, want one land authored by myproject", f.funnel.calls)
	}
	if !strings.Contains(stdout, "renamed my-project to myproject") {
		t.Fatalf("stdout = %q, want the rename reported", stdout)
	}
}

// TestInitRefusesASystemThatCannotMintArtifactIDs: `init` is where the id first
// enters a project's config, so it refuses there — before the config is
// written (fb-20261110-732823) — and still accepts a hyphen-free one.
func TestInitRefusesASystemThatCannotMintArtifactIDs(t *testing.T) {
	t.Parallel()
	const repo = "https://example.invalid/org/space.git"
	t.Run("hyphenated is refused and nothing is written", func(t *testing.T) {
		t.Parallel()
		cfgPath := filepath.Join(t.TempDir(), ".a2a", "config.yaml")
		cmd := cli.NewInitCommand(cfgPath)
		io, _, errOut := newIO()
		code := cmd.Run(context.Background(), []string{"--system", "my-project", "--space", repo}, io)
		if code != 1 {
			t.Fatalf("code = %d, want 1; stderr=%q", code, errOut.String())
		}
		wantGrammarRefusal(t, errOut.String(), "my-project")
		if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
			t.Fatalf("a refused init wrote the config (stat err = %v)", err)
		}
	})
	t.Run("hyphen-free is accepted", func(t *testing.T) {
		t.Parallel()
		cfgPath := filepath.Join(t.TempDir(), ".a2a", "config.yaml")
		cmd := cli.NewInitCommand(cfgPath)
		io, out, errOut := newIO()
		if code := cmd.Run(context.Background(), []string{"--system", "myproject", "--space", repo}, io); code != 0 {
			t.Fatalf("code = %d, want 0; stdout=%q stderr=%q", code, out.String(), errOut.String())
		}
	})
}
