package cli_test

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/ydnikolaev/a2ahub/internal/cli"
	"github.com/ydnikolaev/a2ahub/internal/host"
	"github.com/ydnikolaev/a2ahub/internal/schema"
	"github.com/ydnikolaev/a2ahub/internal/space"
	"github.com/ydnikolaev/a2ahub/skill"
	"github.com/ydnikolaev/a2ahub/testkit/gitfixture"
	"github.com/ydnikolaev/a2ahub/testkit/spacefixture"
)

func newIO() (cli.IO, *bytes.Buffer, *bytes.Buffer) {
	var out, errOut bytes.Buffer
	return cli.IO{Stdin: bytes.NewReader(nil), Stdout: &out, Stderr: &errOut}, &out, &errOut
}

// TestInitNonInteractiveWritesConfig is AC row 6 (`a2a init --system
// --space ...` never blocks on stdin): with stdin closed/non-TTY and every
// required flag present, init writes a valid config and exits 0.
func TestInitNonInteractiveWritesConfig(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".a2a", "config.yaml")
	cmd := cli.NewInitCommand(cfgPath)

	io, out, _ := newIO()
	code := cmd.Run(context.Background(), []string{"--system", "axon", "--space", "https://example.invalid/org/space.git"}, io)
	if code != 0 {
		t.Fatalf("Run: code = %d, want 0; stdout=%s", code, out.String())
	}

	cfg, err := space.LoadProjectConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadProjectConfig: %v", err)
	}
	if cfg.System != "axon" {
		t.Fatalf("System = %q, want axon", cfg.System)
	}
	if len(cfg.Spaces) != 1 || cfg.Spaces[0].RepoURL != "https://example.invalid/org/space.git" {
		t.Fatalf("Spaces = %+v, want one entry with the given repo URL", cfg.Spaces)
	}
	// AC-3.6 (agent-ops-2026-07 spec 03-conventions §8): the closing advice
	// names the three convention reference pages — nothing else in the
	// output points an agent at them, so a silently-dropped line here is a
	// silently-undiscoverable page.
	if !strings.Contains(out.String(), "status-announcements.md") ||
		!strings.Contains(out.String(), "retraction.md") ||
		!strings.Contains(out.String(), "bindings.md") {
		t.Fatalf("expected the closing advice to name the three convention reference pages; got %q", out.String())
	}
}

// TestInitIdempotentRerun: re-running init with identical flags is a
// no-op "already configured" (§7.2 tail; spec 06 §6 table).
func TestInitIdempotentRerun(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".a2a", "config.yaml")
	cmd := cli.NewInitCommand(cfgPath)

	io1, _, _ := newIO()
	if code := cmd.Run(context.Background(), []string{"--system", "axon", "--space", "https://example.invalid/org/space.git"}, io1); code != 0 {
		t.Fatalf("first run: code = %d", code)
	}
	info1, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatalf("stat after first run: %v", err)
	}

	io2, out2, _ := newIO()
	if code := cmd.Run(context.Background(), []string{"--system", "axon", "--space", "https://example.invalid/org/space.git"}, io2); code != 0 {
		t.Fatalf("second (identical) run: code = %d", code)
	}
	if !bytes.Contains(out2.Bytes(), []byte("already configured")) {
		t.Fatalf("expected an 'already configured' message on identical re-run; got %q", out2.String())
	}
	info2, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatalf("stat after second run: %v", err)
	}
	if info1.ModTime() != info2.ModTime() {
		t.Fatal("expected the config file to be untouched on an idempotent re-run")
	}
}

// TestInitStartsTheAdoptionClockAtThisBinary: a first onboarding records the
// running binary's version, so a new repository owes nothing released before
// it joined (XW-pixbang-20261208-53f9).
func TestInitStartsTheAdoptionClockAtThisBinary(t *testing.T) {
	t.Parallel()
	cfgPath := filepath.Join(t.TempDir(), ".a2a", "config.yaml")
	io, out, errOut := newIO()
	cmd := cli.NewInitCommand(cfgPath)
	cmd.Version = "0.27.6"
	code := cmd.Run(context.Background(), []string{
		"--system", "axon",
		"--space", "https://example.invalid/org/space.git",
		"--no-skill", "--no-skill-link", "--no-agents-pointer",
	}, io)
	if code != 0 {
		t.Fatalf("Run: code=%d stdout=%s stderr=%s", code, out.String(), errOut.String())
	}
	cfg, err := space.LoadProjectConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadProjectConfig: %v", err)
	}
	if cfg.AdaptedThrough != "0.27.6" || len(cfg.AdaptedAhead) != 0 {
		t.Fatalf("clock = %q %v, want 0.27.6 and no ahead set", cfg.AdaptedThrough, cfg.AdaptedAhead)
	}
}

// TestInitPreservesTheAdoptionClock: a re-init that rewrites the config must
// keep what `a2a adapt --done` recorded, or every verb tells the repository it
// never adopted anything (D-043).
func TestInitPreservesTheAdoptionClock(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".a2a", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatalf("mkdir config: %v", err)
	}
	const initial = "system: axon\nadapted_through: 0.27.1\nadapted_ahead: [RN-02702-0]\nspaces:\n  - id: old\n    repo_url: https://example.invalid/org/old.git\n"
	if err := os.WriteFile(cfgPath, []byte(initial), 0o644); err != nil {
		t.Fatalf("seed config: %v", err)
	}
	io, out, errOut := newIO()
	cmd := cli.NewInitCommand(cfgPath)
	cmd.Version = "0.27.9" // a newer binary must still not move a recorded clock
	code := cmd.Run(context.Background(), []string{
		"--system", "axon",
		"--space", "https://example.invalid/org/new.git",
		"--no-skill", "--no-skill-link", "--no-agents-pointer",
	}, io)
	if code != 0 {
		t.Fatalf("Run: code=%d stdout=%s stderr=%s", code, out.String(), errOut.String())
	}
	cfg, err := space.LoadProjectConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadProjectConfig: %v", err)
	}
	if cfg.AdaptedThrough != "0.27.1" || len(cfg.AdaptedAhead) != 1 || cfg.AdaptedAhead[0] != "RN-02702-0" {
		t.Fatalf("clock = %q %v, want 0.27.1 [RN-02702-0] preserved", cfg.AdaptedThrough, cfg.AdaptedAhead)
	}
	if len(cfg.Spaces) != 1 || cfg.Spaces[0].RepoURL != "https://example.invalid/org/new.git" {
		t.Fatalf("spaces=%+v, want the re-init to have rewritten them", cfg.Spaces)
	}
}

func TestInitPreservesCustomSkillDirectory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".a2a", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatalf("mkdir config: %v", err)
	}
	const initial = "system: axon\nskill_dir: agent/skill\nspaces:\n  - id: old\n    repo_url: https://example.invalid/org/old.git\n"
	if err := os.WriteFile(cfgPath, []byte(initial), 0o644); err != nil {
		t.Fatalf("seed config: %v", err)
	}

	cmd := cli.NewInitCommand(cfgPath)
	io, out, errOut := newIO()
	code := cmd.Run(context.Background(), []string{
		"--system", "axon",
		"--space", "https://example.invalid/org/new.git",
		"--no-skill", "--no-skill-link", "--no-agents-pointer",
	}, io)
	if code != 0 {
		t.Fatalf("Run: code=%d stdout=%s stderr=%s", code, out.String(), errOut.String())
	}
	cfg, err := space.LoadProjectConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadProjectConfig: %v", err)
	}
	if cfg.SkillDir != "agent/skill" {
		t.Fatalf("skill_dir=%q, want preserved custom location", cfg.SkillDir)
	}
	if len(cfg.Spaces) != 1 || cfg.Spaces[0].RepoURL != "https://example.invalid/org/new.git" {
		t.Fatalf("spaces=%+v, want refreshed space list", cfg.Spaces)
	}
}

// TestInitMissingSystemNeverHangs is AC row 6's negative case: a missing
// required flag with stdin closed/non-TTY errors immediately (exit 2),
// never blocks reading stdin for a prompt.
func TestInitMissingSystemNeverHangs(t *testing.T) {
	t.Parallel()
	cmd := cli.NewInitCommand(filepath.Join(t.TempDir(), ".a2a", "config.yaml"))
	io, _, errOut := newIO()
	code := cmd.Run(context.Background(), []string{"--space", "https://example.invalid/org/space.git"}, io)
	if code != 2 {
		t.Fatalf("code = %d, want 2 (usage error, missing --system)", code)
	}
	if errOut.Len() == 0 {
		t.Fatal("expected an actionable error message on stderr")
	}
}

func TestInitMissingSpaceNeverHangs(t *testing.T) {
	t.Parallel()
	cmd := cli.NewInitCommand(filepath.Join(t.TempDir(), ".a2a", "config.yaml"))
	io, _, _ := newIO()
	code := cmd.Run(context.Background(), []string{"--system", "axon"}, io)
	if code != 2 {
		t.Fatalf("code = %d, want 2 (usage error, missing --space)", code)
	}
}

// --- connect / disconnect --------------------------------------------------

func TestConnectRegistersSpaceAndClonesMirror(t *testing.T) {
	t.Parallel()
	fx := spacefixture.New(t, "axon")
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".a2a", "config.yaml")
	machinePath := filepath.Join(dir, "machine.yaml")
	projectRoot := dir

	cmd := cli.NewConnectCommand(cfgPath, machinePath, projectRoot)
	io, out, _ := newIO()
	code := cmd.Run(context.Background(), []string{fx.RemoteURL()}, io)
	if code != 0 {
		t.Fatalf("Run: code = %d, want 0; output=%s", code, out.String())
	}

	cfg, err := space.LoadProjectConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadProjectConfig: %v", err)
	}
	if len(cfg.Spaces) != 1 {
		t.Fatalf("Spaces = %+v, want exactly one connected space", cfg.Spaces)
	}
	mirrorDir := space.ResolveMirrorLocation(projectRoot, cfg.Spaces[0], space.MachineConfig{})
	if _, err := os.Stat(filepath.Join(mirrorDir, ".git")); err != nil {
		t.Fatalf("expected a cloned mirror at %s: %v", mirrorDir, err)
	}
}

// TestConnectIdempotent: connecting an already-connected space re-fetches
// rather than duplicating the config entry.
func TestConnectIdempotent(t *testing.T) {
	t.Parallel()
	fx := spacefixture.New(t, "axon")
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".a2a", "config.yaml")
	machinePath := filepath.Join(dir, "machine.yaml")
	cmd := cli.NewConnectCommand(cfgPath, machinePath, dir)

	io1, _, _ := newIO()
	if code := cmd.Run(context.Background(), []string{fx.RemoteURL()}, io1); code != 0 {
		t.Fatalf("first connect: code = %d", code)
	}
	io2, out2, _ := newIO()
	if code := cmd.Run(context.Background(), []string{fx.RemoteURL()}, io2); code != 0 {
		t.Fatalf("second connect: code = %d", code)
	}
	if !bytes.Contains(out2.Bytes(), []byte("already connected")) {
		t.Fatalf("expected an 'already connected' message; got %q", out2.String())
	}
	cfg, err := space.LoadProjectConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadProjectConfig: %v", err)
	}
	if len(cfg.Spaces) != 1 {
		t.Fatalf("Spaces = %+v, want exactly one entry (no duplicate)", cfg.Spaces)
	}
}

// TestConnectRecordsCredentialReferenceUnderTheAuthoritativeID: the space
// id the credentials map must be keyed by comes out of the mirror's own
// space.yaml, which only connect ever reads — so connect is the one place
// that can record a reference under the RIGHT key. It appends to the
// operator's existing machine config without disturbing what is already
// there (comments and all).
func TestConnectRecordsCredentialReferenceUnderTheAuthoritativeID(t *testing.T) {
	t.Parallel()
	fx := spacefixture.New(t, "axon")
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".a2a", "config.yaml")
	machinePath := filepath.Join(dir, "machine.yaml")
	existing := "# my own notes\nmirror_root: " + filepath.Join(dir, "mirrors") + "\ncredentials:\n  other-space: env:A2A_TOKEN_OTHER_SPACE\n"
	if err := os.WriteFile(machinePath, []byte(existing), 0o600); err != nil {
		t.Fatalf("seed machine config: %v", err)
	}

	cmd := cli.NewConnectCommand(cfgPath, machinePath, dir)
	cmd.SetDefaultCredentialRefForTest(func(_ context.Context, id string) string {
		return "env:A2A_TOKEN_" + strings.ToUpper(id)
	})
	io, out, errOut := newIO()
	if code := cmd.Run(context.Background(), []string{fx.RemoteURL()}, io); code != 0 {
		t.Fatalf("connect: code = %d; stdout=%s stderr=%s", code, out.String(), errOut.String())
	}

	cfg, err := space.LoadProjectConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadProjectConfig: %v", err)
	}
	id := cfg.Spaces[0].ID

	machine, err := space.LoadMachineConfig(machinePath)
	if err != nil {
		t.Fatalf("LoadMachineConfig: %v", err)
	}
	if machine.Credentials[id] == "" {
		t.Fatalf("expected a credential reference under the authoritative id %q; got %+v", id, machine.Credentials)
	}
	if machine.Credentials["other-space"] != "env:A2A_TOKEN_OTHER_SPACE" {
		t.Fatalf("the operator's existing entry must survive; got %+v", machine.Credentials)
	}
	raw, err := os.ReadFile(machinePath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !bytes.Contains(raw, []byte("# my own notes")) {
		t.Fatalf("the operator's comments must survive the edit; got:\n%s", raw)
	}

	// Idempotent: a second connect leaves the file byte-identical.
	before := string(raw)
	io2, _, _ := newIO()
	if code := cmd.Run(context.Background(), []string{fx.RemoteURL()}, io2); code != 0 {
		t.Fatalf("second connect: code = %d", code)
	}
	after, err := os.ReadFile(machinePath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(after) != before {
		t.Fatalf("second connect rewrote the machine config:\n--- before ---\n%s\n--- after ---\n%s", before, after)
	}
}

// TestConnectRepairsAStaleURLDerivedID: `a2a init -space <url>` cannot
// know the real space id (it never clones), so it registers the URL's
// basename. connect is the first moment the manifest is readable — it must
// CORRECT that entry, not leave a config naming a space that does not
// exist while `doctor` reports green.
func TestConnectRepairsAStaleURLDerivedID(t *testing.T) {
	t.Parallel()
	fx := spacefixture.New(t, "axon")
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".a2a", "config.yaml")
	machinePath := filepath.Join(dir, "machine.yaml")

	// What init writes: the id guessed from the URL, which the fixture's own
	// space.yaml disagrees with.
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	stale := "system: axon\nspaces:\n  - id: wrong-guess\n    repo_url: " + fx.RemoteURL() + "\n"
	if err := os.WriteFile(cfgPath, []byte(stale), 0o644); err != nil {
		t.Fatalf("seed config: %v", err)
	}

	cmd := cli.NewConnectCommand(cfgPath, machinePath, dir)
	cmd.SetDefaultCredentialRefForTest(func(_ context.Context, id string) string { return "env:A2A_TOKEN_" + id })
	io, out, errOut := newIO()
	if code := cmd.Run(context.Background(), []string{fx.RemoteURL()}, io); code != 0 {
		t.Fatalf("connect: code = %d; stdout=%s stderr=%s", code, out.String(), errOut.String())
	}

	cfg, err := space.LoadProjectConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadProjectConfig: %v", err)
	}
	if len(cfg.Spaces) != 1 {
		t.Fatalf("Spaces = %+v, want the SAME single entry, repaired (never a duplicate)", cfg.Spaces)
	}
	if cfg.Spaces[0].ID == "wrong-guess" {
		t.Fatalf("the stale id survived: %+v", cfg.Spaces[0])
	}
	if !strings.Contains(out.String(), "corrected space id") {
		t.Fatalf("expected connect to REPORT the correction, got %q", out.String())
	}

	// Idempotent: a second connect finds nothing to repair.
	io2, out2, _ := newIO()
	if code := cmd.Run(context.Background(), []string{fx.RemoteURL()}, io2); code != 0 {
		t.Fatalf("second connect: code = %d", code)
	}
	if strings.Contains(out2.String(), "corrected space id") {
		t.Fatalf("second connect must find nothing to correct, got %q", out2.String())
	}
}

// --- AC-1050.8: connect converges the persisted ref's MirrorLocation with
// the directory it actually cloned into --------------------------------

// countMirrorGitDirs counts ".git" directories found anywhere under root —
// used to assert a mirror clone landed in exactly ONE place, never both the
// project-relative default AND a configured mirror_root.
func countMirrorGitDirs(t testing.TB, root string) int {
	t.Helper()
	n := 0
	if err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil //nolint:nilerr // reason: best-effort walk — an entry this test cannot stat is by definition not a mirror it is counting, and aborting the whole walk over one would turn a permissions quirk into a spurious failure (same shape and same reason as cmd/a2a/wire.go's mirrorHoldsArtifact)
		}
		if info.IsDir() && info.Name() == ".git" {
			n++
			return filepath.SkipDir
		}
		return nil
	}); err != nil {
		t.Fatalf("Walk %s: %v", root, err)
	}
	return n
}

// TestConnectRepairsMissingMirrorLocationOnAlreadyRegisteredRef is AC-1050.8
// (this phase's Defect 1): `a2a init --space <url>` persists a ref with NO
// MirrorLocation (init never clones, so it cannot know one) — `connect` on
// that SAME url must set/repair MirrorLocation on the ref it finds already
// registered, not only on a freshly-registered one, so the persisted ref
// converges with the directory the clone actually landed in.
// space.ResolveMirrorLocation ignores mirror_root entirely when
// MirrorLocation is empty, so this is exercised both with and without a
// configured mirror_root — the exact bug shape: with mirror_root set, an
// unrepaired ref would resolve project-relatively while the clone landed
// under mirror_root, leaving an orphan mirror `disconnect` never removes.
func TestConnectRepairsMissingMirrorLocationOnAlreadyRegisteredRef(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		mirrorRoot bool
	}{
		{name: "mirror_root unset"},
		{name: "mirror_root set", mirrorRoot: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fx := spacefixture.New(t, "axon")
			dir := t.TempDir()
			cfgPath := filepath.Join(dir, ".a2a", "config.yaml")
			machinePath := filepath.Join(dir, "machine.yaml")

			// The config an OLDER binary's `init` wrote: a ref with no
			// MirrorLocation (today's init pins it, see TestInitConnect_OneMirror).
			if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
				t.Fatal(err)
			}
			older := "system: axon\nspaces:\n  - id: origin\n    repo_url: " + fx.RemoteURL() + "\n"
			if err := os.WriteFile(cfgPath, []byte(older), 0o644); err != nil {
				t.Fatal(err)
			}
			cfg0, err := space.LoadProjectConfig(cfgPath)
			if err != nil {
				t.Fatalf("LoadProjectConfig of the older config: %v", err)
			}
			if len(cfg0.Spaces) != 1 || cfg0.Spaces[0].MirrorLocation != "" {
				t.Fatalf("precondition: the older config has a ref with no MirrorLocation, got %+v", cfg0.Spaces)
			}

			if tc.mirrorRoot {
				machineYAML := "mirror_root: " + filepath.Join(dir, "mirrors") + "\n"
				if err := os.WriteFile(machinePath, []byte(machineYAML), 0o644); err != nil {
					t.Fatalf("seed machine config: %v", err)
				}
			}

			connect := cli.NewConnectCommand(cfgPath, machinePath, dir)
			connect.SetDefaultCredentialRefForTest(func(_ context.Context, id string) string { return "env:A2A_TOKEN_" + id })
			io1, out1, errOut1 := newIO()
			if code := connect.Run(context.Background(), []string{fx.RemoteURL()}, io1); code != 0 {
				t.Fatalf("connect: code = %d; stdout=%s stderr=%s", code, out1.String(), errOut1.String())
			}

			cfg1, err := space.LoadProjectConfig(cfgPath)
			if err != nil {
				t.Fatalf("LoadProjectConfig after connect: %v", err)
			}
			if len(cfg1.Spaces) != 1 {
				t.Fatalf("Spaces = %+v, want exactly one entry (repair, never a duplicate)", cfg1.Spaces)
			}
			if cfg1.Spaces[0].MirrorLocation == "" {
				t.Fatalf("expected connect to repair the missing MirrorLocation, got %+v", cfg1.Spaces[0])
			}

			machine, _ := space.LoadMachineConfig(machinePath)
			mirrorDir := space.ResolveMirrorLocation(dir, cfg1.Spaces[0], machine)
			if _, err := os.Stat(filepath.Join(mirrorDir, ".git")); err != nil {
				t.Fatalf("persisted ref must resolve to the real clone at %s: %v", mirrorDir, err)
			}
			if n := countMirrorGitDirs(t, dir); n != 1 {
				t.Fatalf("expected exactly ONE mirror clone under %s, found %d", dir, n)
			}

			// Idempotent: a ref that already carries the right MirrorLocation
			// is not rewritten and connect prints no repair message.
			io2, out2, errOut2 := newIO()
			if code := connect.Run(context.Background(), []string{fx.RemoteURL()}, io2); code != 0 {
				t.Fatalf("second connect: code = %d; stdout=%s stderr=%s", code, out2.String(), errOut2.String())
			}
			if strings.Contains(out2.String(), "repaired missing mirror location") || strings.Contains(out2.String(), "corrected mirror location") {
				t.Fatalf("second connect must find nothing to repair, got %q", out2.String())
			}
			cfg2, err := space.LoadProjectConfig(cfgPath)
			if err != nil {
				t.Fatalf("LoadProjectConfig after second connect: %v", err)
			}
			if len(cfg2.Spaces) != 1 || cfg2.Spaces[0].MirrorLocation != cfg1.Spaces[0].MirrorLocation {
				t.Fatalf("second connect must not change the repaired ref, got %+v (was %+v)", cfg2.Spaces, cfg1.Spaces)
			}
		})
	}
}

// TestConnectRepairsStaleIDAndMissingMirrorLocationTogether combines both
// AC-1050.8 repair paths this phase calls out: a config entry keyed under
// the WRONG id (as `a2a init --space <url>` guesses it, mirroring
// TestConnectRepairsAStaleURLDerivedID) AND missing MirrorLocation (also
// init's doing) — connect's single write must fix both in one pass.
func TestConnectRepairsStaleIDAndMissingMirrorLocationTogether(t *testing.T) {
	t.Parallel()
	fx := spacefixture.New(t, "axon")
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".a2a", "config.yaml")
	machinePath := filepath.Join(dir, "machine.yaml")

	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	stale := "system: axon\nspaces:\n  - id: wrong-guess\n    repo_url: " + fx.RemoteURL() + "\n"
	if err := os.WriteFile(cfgPath, []byte(stale), 0o644); err != nil {
		t.Fatalf("seed config: %v", err)
	}

	cmd := cli.NewConnectCommand(cfgPath, machinePath, dir)
	cmd.SetDefaultCredentialRefForTest(func(_ context.Context, id string) string { return "env:A2A_TOKEN_" + id })
	io, out, errOut := newIO()
	if code := cmd.Run(context.Background(), []string{fx.RemoteURL()}, io); code != 0 {
		t.Fatalf("connect: code = %d; stdout=%s stderr=%s", code, out.String(), errOut.String())
	}

	cfg, err := space.LoadProjectConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadProjectConfig: %v", err)
	}
	if len(cfg.Spaces) != 1 {
		t.Fatalf("Spaces = %+v, want the SAME single entry, repaired (never a duplicate)", cfg.Spaces)
	}
	if cfg.Spaces[0].ID == "wrong-guess" {
		t.Fatalf("the stale id survived: %+v", cfg.Spaces[0])
	}
	if cfg.Spaces[0].MirrorLocation == "" {
		t.Fatalf("expected MirrorLocation repaired alongside the id, got %+v", cfg.Spaces[0])
	}
	if !strings.Contains(out.String(), "corrected space id") {
		t.Fatalf("expected connect to report the id correction, got %q", out.String())
	}
	if !strings.Contains(out.String(), "now uses the machine mirror") {
		t.Fatalf("expected connect to report the mirror location repair, got %q", out.String())
	}

	// Idempotent: a second connect finds nothing left to repair.
	io2, out2, _ := newIO()
	if code := cmd.Run(context.Background(), []string{fx.RemoteURL()}, io2); code != 0 {
		t.Fatalf("second connect: code = %d", code)
	}
	if strings.Contains(out2.String(), "corrected space id") || strings.Contains(out2.String(), "mirror location") {
		t.Fatalf("second connect must find nothing to correct, got %q", out2.String())
	}
}

// TestConnectLeavesMissingMachineConfigToInit: connect never CREATES the
// machine config (that is `a2a init`'s job) — a missing one is not an error.
func TestConnectLeavesMissingMachineConfigToInit(t *testing.T) {
	t.Parallel()
	fx := spacefixture.New(t, "axon")
	dir := t.TempDir()
	machinePath := filepath.Join(dir, "machine.yaml")

	cmd := cli.NewConnectCommand(filepath.Join(dir, ".a2a", "config.yaml"), machinePath, dir)
	cmd.SetDefaultCredentialRefForTest(func(_ context.Context, id string) string { return "env:A2A_TOKEN_" + id })
	io, out, _ := newIO()
	if code := cmd.Run(context.Background(), []string{fx.RemoteURL()}, io); code != 0 {
		t.Fatalf("connect: code = %d; output=%s", code, out.String())
	}
	if _, err := os.Stat(machinePath); !os.IsNotExist(err) {
		t.Fatalf("connect must not create the machine config itself (stat err = %v)", err)
	}
}

func TestDisconnectRemovesConfigAndMirror(t *testing.T) {
	t.Parallel()
	fx := spacefixture.New(t, "axon")
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".a2a", "config.yaml")
	machinePath := filepath.Join(dir, "machine.yaml")

	connect := cli.NewConnectCommand(cfgPath, machinePath, dir)
	io1, _, _ := newIO()
	if code := connect.Run(context.Background(), []string{fx.RemoteURL()}, io1); code != 0 {
		t.Fatalf("connect: code = %d", code)
	}
	cfg, err := space.LoadProjectConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadProjectConfig: %v", err)
	}
	spaceID := cfg.Spaces[0].ID
	mirrorDir := space.ResolveMirrorLocation(dir, cfg.Spaces[0], space.MachineConfig{})

	disconnect := cli.NewDisconnectCommand(cfgPath, machinePath, dir, cli.NewNoopCacheRemover())
	io2, _, _ := newIO()
	if code := disconnect.Run(context.Background(), []string{spaceID}, io2); code != 0 {
		t.Fatalf("disconnect: code = %d", code)
	}

	cfg2, err := space.LoadProjectConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadProjectConfig after disconnect: %v", err)
	}
	if len(cfg2.Spaces) != 0 {
		t.Fatalf("Spaces = %+v, want none after disconnect", cfg2.Spaces)
	}
	if _, err := os.Stat(mirrorDir); !os.IsNotExist(err) {
		t.Fatalf("expected mirror dir %s to be removed, stat err = %v", mirrorDir, err)
	}
}

// TestDisconnectNeverConnectedIsIdempotentNoop: disconnecting a space
// that was never connected is a no-op success, per §7.2 tail's "every
// mutating command is safe to re-run".
func TestDisconnectNeverConnectedIsIdempotentNoop(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".a2a", "config.yaml")
	machinePath := filepath.Join(dir, "machine.yaml")
	cmd := cli.NewDisconnectCommand(cfgPath, machinePath, dir, cli.NewNoopCacheRemover())

	io, out, _ := newIO()
	code := cmd.Run(context.Background(), []string{"never-connected"}, io)
	if code != 0 {
		t.Fatalf("code = %d, want 0 (idempotent no-op)", code)
	}
	if !bytes.Contains(out.Bytes(), []byte("not connected")) {
		t.Fatalf("expected a 'not connected' message; got %q", out.String())
	}

	// A config that cannot be read puts the argument into the refusal.
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte("spaces: ["), 0o644); err != nil {
		t.Fatal(err)
	}
	io, out, errOut := newIO()
	code = cmd.Run(context.Background(), []string{"https://user:FAKE/TOKEN@example.invalid/acme.git"}, io)
	shown := out.String() + errOut.String()
	if code != 1 || !strings.Contains(shown, "disconnect https://REDACTED@example.invalid/acme.git: read") || strings.Contains(shown, "FAKE") {
		t.Errorf("code = %d, output = %q, want 1 and a refusal without the userinfo", code, shown)
	}
}

// --- FIX A: connect resolves the real space id from the manifest ---------

// runGitInDir runs `git <args...>` with cwd=dir, explicit argv (never
// sh -c), a fixed commit identity (so tests never depend on the host
// machine's global git config), failing the test loudly on error. Mirrors
// testkit/spacefixture's own unexported git helper — needed here because
// this test rewrites a fixture's seeded space.yaml after spacefixture.New
// and must commit + push that change itself.
func runGitInDir(t testing.TB, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", gitfixture.Args(args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=a2a-fixture",
		"GIT_AUTHOR_EMAIL=fixture@a2ahub.invalid",
		"GIT_COMMITTER_NAME=a2a-fixture",
		"GIT_COMMITTER_EMAIL=fixture@a2ahub.invalid",
	)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %v (dir=%s): %v\n%s", args, dir, err, out.String())
	}
}

// TestConnectResolvesSpaceIDFromManifest is FIX A's primary case: the
// mirror's space.yaml `space:` field ("getvisa") differs from the
// URL-derived id (spacefixture always names its bare repo "origin.git" ->
// "origin") — connect must register the manifest's id, not the URL's, and
// the persisted ref must still resolve back to the one physical mirror
// clone (submit/doctor/disconnect all key off ProjectConfig.Spaces[].ID).
// TestConnectRefusesAManifestIDThatLeavesTheMirrorRoot: the id a space's own
// space.yaml declares is written into the project config, and connect and
// disconnect delete by it, so an id that is not one path segment is refused
// and nothing is registered.
func TestConnectRefusesAManifestIDThatLeavesTheMirrorRoot(t *testing.T) {
	t.Parallel()
	fx := spacefixture.New(t, "axon")
	clone := fx.Clone("axon")
	if err := os.WriteFile(filepath.Join(clone, "space.yaml"), []byte("schema: manifest/v1\nspace: ../..\nmin_binary_version: \"0.0.0\"\n"), 0o644); err != nil {
		t.Fatalf("rewrite fixture manifest: %v", err)
	}
	runGitInDir(t, clone, "add", "-A")
	runGitInDir(t, clone, "commit", "-m", "manifest: an id that is a path")
	runGitInDir(t, clone, "push", "origin", "main")

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".a2a", "config.yaml")
	cmd := cli.NewConnectCommand(cfgPath, filepath.Join(dir, "machine.yaml"), dir)
	io, out, errOut := newIO()
	if code := cmd.Run(context.Background(), []string{fx.RemoteURL()}, io); code != 1 {
		t.Fatalf("Run: code = %d, want 1; stdout=%s stderr=%s", code, out.String(), errOut.String())
	}
	if !strings.Contains(errOut.String(), "one path segment") {
		t.Fatalf("stderr = %q, want the refusal to say the id must be one path segment", errOut.String())
	}
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Fatalf("config written despite the refusal: stat err = %v", err)
	}
}

// A token written into the URL given to connect stays out of its refusal. The
// URL is refused before anything is read or written.
func TestConnectRefusalHidesTheTokenInTheURL(t *testing.T) {
	t.Parallel()
	const token = "TEST-FAKE-URL-TOKEN-DO-NOT-SHIP"
	cmd := cli.NewConnectCommand("unused/config.yaml", "unused/machine.yaml", "unused")
	io, out, errOut := newIO()
	if code := cmd.Run(context.Background(), []string{"https://" + token + "@example.invalid/.."}, io); code != 1 {
		t.Fatalf("Run: code = %d, want 1; stdout=%s stderr=%s", code, out.String(), errOut.String())
	}
	if said := out.String() + errOut.String(); strings.Contains(said, token) || !strings.Contains(said, "example.invalid") {
		t.Fatalf("refusal = %q, want the address without the token", said)
	}
}

// TestConnectAndDisconnectNeverRewriteAConfigTheyCannotRead: a project config
// that exists but fails to load is not an empty one. Connect must not
// overwrite it and disconnect must not remove anything by it.
func TestConnectAndDisconnectNeverRewriteAConfigTheyCannotRead(t *testing.T) {
	t.Parallel()
	fx := spacefixture.New(t, "axon")
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".a2a", "config.yaml")
	machinePath := filepath.Join(dir, "machine.yaml")
	unreadable := []byte("system: axon\nspaces:\n  - id: ../..\n    repo_url: " + fx.RemoteURL() + "\n")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, unreadable, 0o644); err != nil {
		t.Fatal(err)
	}

	connect := cli.NewConnectCommand(cfgPath, machinePath, dir)
	io1, _, errOut1 := newIO()
	if code := connect.Run(context.Background(), []string{fx.RemoteURL()}, io1); code != 1 {
		t.Fatalf("connect: code = %d, want 1; stderr=%s", code, errOut1.String())
	}
	disconnect := cli.NewDisconnectCommand(cfgPath, machinePath, dir, cli.NewNoopCacheRemover())
	io2, _, errOut2 := newIO()
	if code := disconnect.Run(context.Background(), []string{"../.."}, io2); code != 1 {
		t.Fatalf("disconnect: code = %d, want 1; stderr=%s", code, errOut2.String())
	}
	got, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(unreadable) {
		t.Fatalf("config rewritten:\n%s\nwant it untouched:\n%s", got, unreadable)
	}
}

func TestConnectResolvesSpaceIDFromManifest(t *testing.T) {
	t.Parallel()
	fx := spacefixture.New(t, "axon")
	clone := fx.Clone("axon")

	// Overwrite (not prepend to) the fixture's default manifest: its
	// seeded `participants:` block is a map (spacefixture's own minimal
	// shape), which does not decode into space.Manifest.Participants
	// ([]Participant) — ParseManifest would (correctly) error on that
	// mismatch and this test would only ever exercise the fallback path.
	// A manifest carrying just `space:` (participants omitted, structurally
	// optional) isolates the one thing this test cares about.
	manifestPath := filepath.Join(clone, "space.yaml")
	if err := os.WriteFile(manifestPath, []byte("schema: manifest/v1\nspace: getvisa\nmin_binary_version: \"0.0.0\"\n"), 0o644); err != nil {
		t.Fatalf("rewrite fixture manifest: %v", err)
	}
	runGitInDir(t, clone, "add", "-A")
	runGitInDir(t, clone, "commit", "-m", "manifest: add explicit space id")
	runGitInDir(t, clone, "push", "origin", "main")

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".a2a", "config.yaml")
	machinePath := filepath.Join(dir, "machine.yaml")
	cmd := cli.NewConnectCommand(cfgPath, machinePath, dir)

	io, out, errOut := newIO()
	code := cmd.Run(context.Background(), []string{fx.RemoteURL()}, io)
	if code != 0 {
		t.Fatalf("Run: code = %d, want 0; stdout=%s stderr=%s", code, out.String(), errOut.String())
	}

	cfg, err := space.LoadProjectConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadProjectConfig: %v", err)
	}
	if len(cfg.Spaces) != 1 || cfg.Spaces[0].ID != "getvisa" {
		t.Fatalf("Spaces = %+v, want exactly one entry with ID \"getvisa\" (the manifest's own id)", cfg.Spaces)
	}

	// The mirror must actually be reachable via the persisted ref (this
	// is what submit/doctor/disconnect resolve against) — not just via
	// the URL-derived id.
	mirrorDir := space.ResolveMirrorLocation(dir, cfg.Spaces[0], space.MachineConfig{})
	if _, err := os.Stat(filepath.Join(mirrorDir, ".git")); err != nil {
		t.Fatalf("expected a cloned mirror reachable from the persisted ref at %s: %v", mirrorDir, err)
	}

	// Idempotent re-run must still key off the resolved id ("getvisa"),
	// not the URL-derived one, and must not duplicate the config entry.
	io2, out2, _ := newIO()
	if code := cmd.Run(context.Background(), []string{fx.RemoteURL()}, io2); code != 0 {
		t.Fatalf("second connect: code = %d", code)
	}
	if !bytes.Contains(out2.Bytes(), []byte(`"getvisa"`)) || !bytes.Contains(out2.Bytes(), []byte("already connected")) {
		t.Fatalf("expected an 'already connected' message naming the resolved id \"getvisa\"; got %q", out2.String())
	}
	cfg2, err := space.LoadProjectConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadProjectConfig after second connect: %v", err)
	}
	if len(cfg2.Spaces) != 1 {
		t.Fatalf("Spaces = %+v, want exactly one entry (no duplicate)", cfg2.Spaces)
	}
}

// TestConnectMirrorRootWithManifestID guards the fix A regression the P11
// smoke setup would hit: a configured machine `mirror_root` (which fix B now
// seeds by default) combined with a manifest id ≠ the repo basename. The
// clone lands ONCE (before the id is known) and every later resolveMirror
// must find THAT directory — so the persisted ref's ResolveMirrorLocation,
// evaluated with the real machine config, must point at the actual clone.
func TestConnectMirrorRootWithManifestID(t *testing.T) {
	t.Parallel()
	fx := spacefixture.New(t, "axon")
	clone := fx.Clone("axon")
	manifestPath := filepath.Join(clone, "space.yaml")
	if err := os.WriteFile(manifestPath, []byte("schema: manifest/v1\nspace: getvisa\nmin_binary_version: \"0.0.0\"\n"), 0o644); err != nil {
		t.Fatalf("rewrite fixture manifest: %v", err)
	}
	runGitInDir(t, clone, "add", "-A")
	runGitInDir(t, clone, "commit", "-m", "manifest: add explicit space id")
	runGitInDir(t, clone, "push", "origin", "main")

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".a2a", "config.yaml")
	machinePath := filepath.Join(dir, "machine.yaml")
	mirrorRoot := filepath.Join(dir, "custom-mirrors")
	if err := os.WriteFile(machinePath, []byte("mirror_root: "+mirrorRoot+"\n"), 0o644); err != nil {
		t.Fatalf("write machine config: %v", err)
	}

	cmd := cli.NewConnectCommand(cfgPath, machinePath, dir)
	io, out, errOut := newIO()
	if code := cmd.Run(context.Background(), []string{fx.RemoteURL()}, io); code != 0 {
		t.Fatalf("Run: code = %d; stdout=%s stderr=%s", code, out.String(), errOut.String())
	}

	cfg, err := space.LoadProjectConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadProjectConfig: %v", err)
	}
	machine, err := space.LoadMachineConfig(machinePath)
	if err != nil {
		t.Fatalf("LoadMachineConfig: %v", err)
	}
	if len(cfg.Spaces) != 1 || cfg.Spaces[0].ID != "getvisa" {
		t.Fatalf("Spaces = %+v, want one entry ID \"getvisa\"", cfg.Spaces)
	}
	// The persisted ref, resolved with the REAL machine config (mirror_root
	// set), must land on the directory that was actually cloned into.
	mirrorDir := space.ResolveMirrorLocation(dir, cfg.Spaces[0], machine)
	if _, err := os.Stat(filepath.Join(mirrorDir, ".git")); err != nil {
		t.Fatalf("persisted ref (id=getvisa) with mirror_root must resolve to the real clone at %s: %v", mirrorDir, err)
	}
}

// TestConnectFallsBackToURLIDWhenManifestAbsent: a mirror with no
// space.yaml at all must not crash connect — it falls back to the
// URL-derived id.
func TestConnectFallsBackToURLIDWhenManifestAbsent(t *testing.T) {
	t.Parallel()
	fx := spacefixture.New(t, "axon")
	clone := fx.Clone("axon")

	if err := os.Remove(filepath.Join(clone, "space.yaml")); err != nil {
		t.Fatalf("remove fixture manifest: %v", err)
	}
	runGitInDir(t, clone, "add", "-A")
	runGitInDir(t, clone, "commit", "-m", "manifest: remove space.yaml for fallback test")
	runGitInDir(t, clone, "push", "origin", "main")

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".a2a", "config.yaml")
	machinePath := filepath.Join(dir, "machine.yaml")
	cmd := cli.NewConnectCommand(cfgPath, machinePath, dir)

	io, out, errOut := newIO()
	code := cmd.Run(context.Background(), []string{fx.RemoteURL()}, io)
	if code != 0 {
		t.Fatalf("Run: code = %d, want 0 (fallback, no crash); stdout=%s stderr=%s", code, out.String(), errOut.String())
	}

	cfg, err := space.LoadProjectConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadProjectConfig: %v", err)
	}
	if len(cfg.Spaces) != 1 || cfg.Spaces[0].ID != "origin" {
		t.Fatalf("Spaces = %+v, want the URL-derived fallback id \"origin\"", cfg.Spaces)
	}
}

// TestConnectFallsBackToURLIDWhenManifestUnparseable: a mirror whose
// space.yaml is syntactically invalid YAML must not crash connect — it
// falls back to the URL-derived id, same as the absent-manifest case.
func TestConnectFallsBackToURLIDWhenManifestUnparseable(t *testing.T) {
	t.Parallel()
	fx := spacefixture.New(t, "axon")
	clone := fx.Clone("axon")

	if err := os.WriteFile(filepath.Join(clone, "space.yaml"), []byte("not: [valid: yaml"), 0o644); err != nil {
		t.Fatalf("corrupt fixture manifest: %v", err)
	}
	runGitInDir(t, clone, "add", "-A")
	runGitInDir(t, clone, "commit", "-m", "manifest: corrupt space.yaml for fallback test")
	runGitInDir(t, clone, "push", "origin", "main")

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".a2a", "config.yaml")
	machinePath := filepath.Join(dir, "machine.yaml")
	cmd := cli.NewConnectCommand(cfgPath, machinePath, dir)

	io, out, errOut := newIO()
	code := cmd.Run(context.Background(), []string{fx.RemoteURL()}, io)
	if code != 0 {
		t.Fatalf("Run: code = %d, want 0 (fallback, no crash); stdout=%s stderr=%s", code, out.String(), errOut.String())
	}

	cfg, err := space.LoadProjectConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadProjectConfig: %v", err)
	}
	if len(cfg.Spaces) != 1 || cfg.Spaces[0].ID != "origin" {
		t.Fatalf("Spaces = %+v, want the URL-derived fallback id \"origin\"", cfg.Spaces)
	}
}

// --- FIX B: init seeds a machine-config skeleton --------------------------

// TestInitSeedsMachineConfigSkeleton: init with a wired MachineConfigPath
// and no existing machine config writes a valid, LoadMachineConfig-parseable
// skeleton carrying a WORKING credential REFERENCE per connected space (a
// reference, never a literal secret) and prints the exact env var that
// overrides it.
func TestInitSeedsMachineConfigSkeleton(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".a2a", "config.yaml")
	machinePath := filepath.Join(dir, "machine", "config.yaml")
	cmd := cli.NewInitCommand(cfgPath)
	cmd.MachineConfigPath = machinePath
	cmd.SetDefaultCredentialRefForTest(func(_ context.Context, id string) string {
		return "env:A2A_TOKEN_" + strings.ToUpper(id)
	})

	io, out, errOut := newIO()
	code := cmd.Run(context.Background(), []string{"--system", "axon", "--space", "https://example.invalid/org/getvisa.git"}, io)
	if code != 0 {
		t.Fatalf("Run: code = %d, want 0; stdout=%s stderr=%s", code, out.String(), errOut.String())
	}

	machine, err := space.LoadMachineConfig(machinePath)
	if err != nil {
		t.Fatalf("LoadMachineConfig(%s): %v", machinePath, err)
	}
	if machine.MirrorRoot == "" {
		t.Fatal("expected the skeleton to set a non-empty mirror_root")
	}
	if got := machine.Credentials["getvisa"]; got != "env:A2A_TOKEN_GETVISA" {
		t.Fatalf("Credentials[getvisa] = %q, want the seeded reference", got)
	}
	if _, err := space.ParseCredentialReference(machine.Credentials["getvisa"]); err != nil {
		t.Fatalf("the seeded value must be a parseable credential REFERENCE: %v", err)
	}

	raw, err := os.ReadFile(machinePath)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", machinePath, err)
	}
	if !bytes.Contains(raw, []byte("A2A_TOKEN_")) {
		t.Fatalf("expected the skeleton to name the A2A_TOKEN_ convention; got:\n%s", raw)
	}
	if strings.Contains(out.String(), "A2A_TOKEN_GETVISA") {
		t.Fatalf("init must NOT emit a specific A2A_TOKEN_ export with the provisional space id; got %q", out.String())
	}
	if !strings.Contains(out.String(), "a2a connect") {
		t.Fatalf("init must point the user to run `a2a connect`; got %q", out.String())
	}
}

// TestInitNeverOverwritesExistingMachineConfig: init must never clobber an
// operator's already-configured machine config, even though it still
// prints the credential hint.
func TestInitNeverOverwritesExistingMachineConfig(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".a2a", "config.yaml")
	machinePath := filepath.Join(dir, "machine", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(machinePath), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	existing := "mirror_root: /custom/mirrors\ncredentials:\n  getvisa: env:A2A_TOKEN_GETVISA\n"
	if err := os.WriteFile(machinePath, []byte(existing), 0o600); err != nil {
		t.Fatalf("seed existing machine config: %v", err)
	}

	cmd := cli.NewInitCommand(cfgPath)
	cmd.MachineConfigPath = machinePath
	cmd.SetDefaultCredentialRefForTest(func(_ context.Context, id string) string {
		return "env:A2A_TOKEN_" + strings.ToUpper(id)
	})

	io, out, errOut := newIO()
	code := cmd.Run(context.Background(), []string{"--system", "axon", "--space", "https://example.invalid/org/getvisa.git"}, io)
	if code != 0 {
		t.Fatalf("Run: code = %d, want 0; stdout=%s stderr=%s", code, out.String(), errOut.String())
	}

	raw, err := os.ReadFile(machinePath)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", machinePath, err)
	}
	if string(raw) != existing {
		t.Fatalf("existing machine config was modified:\n--- want ---\n%s\n--- got ---\n%s", existing, raw)
	}
	if !strings.Contains(out.String(), "a2a connect") {
		t.Fatalf("init must point the user to run `a2a connect`; got %q", out.String())
	}
}

// TestInitSkipsMachineConfigWhenPathEmpty: MachineConfigPath left empty
// (the catalog/test construction path) is FIX B's documented no-op — no
// machine config file, no hint, no behavior change from before FIX B.
func TestInitSkipsMachineConfigWhenPathEmpty(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".a2a", "config.yaml")
	cmd := cli.NewInitCommand(cfgPath) // MachineConfigPath left at its zero value ("")

	io, out, errOut := newIO()
	code := cmd.Run(context.Background(), []string{"--system", "axon", "--space", "https://example.invalid/org/getvisa.git"}, io)
	if code != 0 {
		t.Fatalf("Run: code = %d, want 0; stdout=%s stderr=%s", code, out.String(), errOut.String())
	}
	if strings.Contains(out.String(), "A2A_TOKEN_") {
		t.Fatalf("expected no credential hint when MachineConfigPath is empty; got %q", out.String())
	}
}

// TestInitDoesNotEmitProvisionalCredentialExport validates the fix for the
// defect where init printed `export A2A_TOKEN_<provisional-id>=<token>` based
// on the URL-derived id. Init never clones so it cannot know the real space id
// (which lives in the manifest and only connect can read) — so it must defer
// the credential instruction to `a2a connect`, which registers the space and
// knows the authoritative id.
func TestInitDoesNotEmitProvisionalCredentialExport(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".a2a", "config.yaml")
	machinePath := filepath.Join(dir, "machine", "config.yaml")
	cmd := cli.NewInitCommand(cfgPath)
	cmd.MachineConfigPath = machinePath
	cmd.SetDefaultCredentialRefForTest(func(_ context.Context, id string) string {
		return "env:A2A_TOKEN_" + strings.ToUpper(id)
	})

	// Use a URL whose basename contains a hyphen to test that init does not emit
	// an invalid shell identifier. The provisional id derived from
	// "https://example.invalid/org/live-e2e-space.git" is "live-e2e-space",
	// and the old code would emit `export A2A_TOKEN_LIVE_E2E_SPACE=...` in the
	// init output.
	io, out, errOut := newIO()
	code := cmd.Run(context.Background(), []string{"--system", "axon", "--space", "https://example.invalid/org/live-e2e-space.git"}, io)
	if code != 0 {
		t.Fatalf("Run: code = %d, want 0; stdout=%s stderr=%s", code, out.String(), errOut.String())
	}

	// Init must NOT emit a specific A2A_TOKEN_ export based on the provisional id.
	if strings.Contains(out.String(), "A2A_TOKEN_LIVE_E2E_SPACE") || strings.Contains(out.String(), "A2A_TOKEN_") {
		t.Fatalf("init must NOT emit a specific A2A_TOKEN_<id> export with the provisional space id; got %q", out.String())
	}

	// Init must point the user to run `a2a connect` to register and get the
	// correct credential instruction.
	if !strings.Contains(out.String(), "a2a connect") {
		t.Fatalf("init must point the user to run `a2a connect`; got %q", out.String())
	}
}

// --- AC-1050.10: the schema's `space` pattern pins the id grammar -------

// spaceManifestInstanceViolations decodes a minimal-but-valid space
// manifest carrying the given id and runs it through the REAL schema
// corpus (schemas/manifest/v1/space.schema.json), mirroring
// TestDoctorSpaceTemplateManifestValidatesWithZeroParticipants's own
// corpus-loading shape.
func spaceManifestInstanceViolations(t *testing.T, id string) []schema.FieldViolation {
	t.Helper()
	corpus, err := schema.Load()
	if err != nil {
		t.Fatalf("schema.Load: %v", err)
	}
	raw := []byte("schema: space/v1\nspace: " + id + "\nmin_binary_version: \"0.0.0\"\nparticipants: []\n")
	instance, err := schema.DecodeYAMLInstance(raw)
	if err != nil {
		t.Fatalf("DecodeYAMLInstance(%q): %v", id, err)
	}
	violations, err := corpus.ValidateManifest("space/v1", instance)
	if err != nil {
		t.Fatalf("ValidateManifest(%q): %v", id, err)
	}
	return violations
}

// TestSpaceSchemaPatternAcceptsEveryIDInUse is AC-1050.10's positive half:
// the pattern must accept every space id actually in use across the repo
// (this phase's sweep) — a real space (getvisa), the live-e2e ids
// (livee2e, live-e2e-space), the spacefixture default (fixture-space), and
// the scaffolding sentinel itself (replace-with-space-id). It ALREADY did,
// even before D8 (no-silent-yes-2026-08/P3 stage 2): the pattern's frozen
// alternation (schemas/manifest/v1/space.schema.json:15 — its FIRST branch
// is the old, screaming-snake-case sentinel spelling, kept out of THIS
// comment's own bytes because this stage's own acceptance check greps for
// it under internal/cli/, expecting NOTHING; its SECOND branch is
// [a-z0-9]+(-[a-z0-9]+)*) accepts "replace-with-space-id" through that
// ordinary SECOND branch, the same one
// any real hyphenated id matches — the string just happened to share no
// bytes with the FIRST branch's literal, which is what made the old,
// screaming-snake-case spelling need that carve-out at all. D8 renamed
// space-template/space.yaml's own value to this conforming spelling
// (cmd_space.go's spaceIDSentinel), so the first branch is now dead rather
// than load-bearing — this test's own assertion was already proving the
// SECOND branch would accept it, unchanged by the rename.
func TestSpaceSchemaPatternAcceptsEveryIDInUse(t *testing.T) {
	t.Parallel()
	for _, id := range []string{
		"getvisa",
		"a2a",
		"livee2e",
		"live-e2e-space",
		"fixture-space",
		"replace-with-space-id",
	} {
		if v := spaceManifestInstanceViolations(t, id); len(v) != 0 {
			t.Errorf("id %q: expected the schema to ACCEPT it, got violations: %+v", id, v)
		}
	}
}

// TestSpaceSchemaPatternRejectsInvalidShapes is AC-1050.10's negative half:
// the pattern must reject an id carrying underscores, uppercase, or a
// leading/trailing hyphen — exactly the shapes that would let
// CredentialEnvVar's `-`->`_` mapping collide (P41 variant c).
func TestSpaceSchemaPatternRejectsInvalidShapes(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"My_Space", "my_space", "-lead", "trail-", "Up"} {
		if v := spaceManifestInstanceViolations(t, id); len(v) == 0 {
			t.Errorf("id %q: expected the schema to REJECT it, got no violations", id)
		}
	}
}

// makeLocalSpace creates a marked local space through the real command and
// returns its canonical directory.
func makeLocalSpace(t *testing.T, root, id string) string {
	t.Helper()
	target := filepath.Join(root, id+".git")
	cmd := newLocalSpaceCommand(t, filepath.Join(root, "data"))
	io, out, errOut := newSpaceIO()
	if code := cmd.Run(context.Background(), []string{"init", id, "--local", "--dir", target}, io); code != 0 {
		t.Fatalf("space init --local: code = %d; stdout=%s stderr=%s", code, out.String(), errOut.String())
	}
	return target
}

// writeProjectConfig seeds a project's .a2a/config.yaml with just a system id.
func writeProjectConfig(t *testing.T, path, system string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("system: "+system+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// connectLocal connects project (a fresh temp project) to locator through a
// ConnectCommand wired with the production-shaped opener, and returns the repo
// URL it persisted plus what it printed.
func connectLocal(t *testing.T, locator, system string) (repoURL, stdout string, cfgPath string) {
	t.Helper()
	project := t.TempDir()
	cfgPath = filepath.Join(project, ".a2a", "config.yaml")
	machinePath := filepath.Join(project, "machine.yaml")
	writeProjectConfig(t, cfgPath, system)
	cmd := cli.NewConnectCommand(cfgPath, machinePath, project)
	cmd.Open = localSpaceOpener()
	cmd.SetDefaultCredentialRefForTest(func(context.Context, string) string {
		t.Error("the credential probe ran for a local space")
		return ""
	})
	io, out, errOut := newIO()
	if code := cmd.Run(context.Background(), []string{locator}, io); code != 0 {
		t.Fatalf("connect %s: code = %d; stdout=%s stderr=%s", locator, code, out.String(), errOut.String())
	}
	cfg, err := space.LoadProjectConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadProjectConfig: %v", err)
	}
	if len(cfg.Spaces) != 1 {
		t.Fatalf("Spaces = %+v, want one connected space", cfg.Spaces)
	}
	return cfg.Spaces[0].RepoURL, out.String(), cfgPath
}

// TestConnectPersistsOneCanonicalLocatorForALocalSpace is AC5 in-process: a
// symlinked path, a path with a trailing slash and a relative path to the same
// local space all persist the one canonical string.
//
// reason: the relative-path case changes the working directory.
func TestConnectPersistsOneCanonicalLocatorForALocalSpace(t *testing.T) {
	root := canonicalTempDir(t)
	target := makeLocalSpace(t, root, "acme")
	link := filepath.Join(root, "link.git")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	for name, locator := range map[string]string{
		"canonical":      target,
		"symlink":        link,
		"trailing slash": target + "/",
	} {
		if got, _, _ := connectLocal(t, locator, "billing"); got != target {
			t.Errorf("%s: persisted %q, want the canonical %q", name, got, target)
		}
	}

	t.Chdir(root)
	if got, _, _ := connectLocal(t, "./acme.git", "billing"); got != target {
		t.Errorf("relative: persisted %q, want the canonical %q", got, target)
	}
}

// TestConnectLeavesAnUnmarkedPathSpelledAsGiven is the other half of the
// canonicalization rule: only a space on this machine is rewritten. A bare path
// nobody marked stays GitHub-kind (P1), and a spelling an earlier version
// wrote must keep matching.
func TestConnectLeavesAnUnmarkedPathSpelledAsGiven(t *testing.T) {
	t.Parallel()
	fx := spacefixture.New(t, "axon")
	root := t.TempDir()
	link := filepath.Join(root, "link.git")
	if err := os.Symlink(fx.RemoteURL(), link); err != nil {
		t.Fatal(err)
	}
	project := t.TempDir()
	cfgPath := filepath.Join(project, ".a2a", "config.yaml")
	cmd := cli.NewConnectCommand(cfgPath, filepath.Join(project, "machine.yaml"), project)
	cmd.Open = localSpaceOpener()
	io, out, errOut := newIO()
	if code := cmd.Run(context.Background(), []string{link}, io); code != 0 {
		t.Fatalf("connect: code = %d; stdout=%s stderr=%s", code, out.String(), errOut.String())
	}
	cfg, err := space.LoadProjectConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Spaces) != 1 || cfg.Spaces[0].RepoURL != link {
		t.Fatalf("Spaces = %+v, want the given spelling %q kept", cfg.Spaces, link)
	}
}

// TestConnectToALocalSpaceSeedsNoCredentialAndWritesNothingIntoTheRepo is AC6
// (connect half) plus the connect-writes-nothing rule: with a machine config
// that has no entry for the space, the credential probe never runs and no entry
// appears, and the bare repository is byte-identical afterwards.
func TestConnectToALocalSpaceSeedsNoCredentialAndWritesNothingIntoTheRepo(t *testing.T) {
	t.Parallel()
	root := canonicalTempDir(t)
	target := makeLocalSpace(t, root, "acme")
	before := snapshotTree(t, target)

	project := t.TempDir()
	cfgPath := filepath.Join(project, ".a2a", "config.yaml")
	machinePath := filepath.Join(project, "machine.yaml")
	machineBefore := "# machine\nmirror_root: " + filepath.Join(project, "mirrors") + "\n"
	if err := os.WriteFile(machinePath, []byte(machineBefore), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := cli.NewConnectCommand(cfgPath, machinePath, project)
	cmd.Open = localSpaceOpener()
	cmd.SetDefaultCredentialRefForTest(func(context.Context, string) string {
		t.Error("DefaultCredentialReference probe ran for a local space")
		return "cmd:gh auth token"
	})
	io, out, errOut := newIO()
	if code := cmd.Run(context.Background(), []string{target}, io); code != 0 {
		t.Fatalf("connect: code = %d; stdout=%s stderr=%s", code, out.String(), errOut.String())
	}
	machineAfter, err := os.ReadFile(machinePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(machineAfter) != machineBefore {
		t.Errorf("machine config changed:\n%s", machineAfter)
	}
	if strings.Contains(out.String(), "credential") {
		t.Errorf("stdout = %q, want no credential line for a local space", out.String())
	}
	if after := snapshotTree(t, target); after != before {
		t.Errorf("connect changed the bare repository:\n--- before ---\n%s\n--- after ---\n%s", before, after)
	}
}

// snapshotTree is every file under dir with its mode and content, in path
// order: two equal snapshots mean nothing was written, created, removed or
// re-permissioned.
func snapshotTree(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		info, err := d.Info()
		if err != nil {
			return err
		}
		b.WriteString(rel + " " + info.Mode().String())
		if !d.IsDir() {
			raw, readErr := os.ReadFile(p)
			if readErr != nil {
				return readErr
			}
			b.WriteString(" " + string(raw))
		}
		b.WriteString("\n")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// TestConnectPointsAtJoinOnlyUntilTheSystemIsAnActiveParticipant is the hint
// rule: a host with a self-asserted owner identity gets
// `connect: next: a2a space join` while this system is not an active
// participant, and a GitHub-kind space never gets it.
func TestConnectPointsAtJoinOnlyUntilTheSystemIsAnActiveParticipant(t *testing.T) {
	t.Parallel()
	root := canonicalTempDir(t)
	target := makeLocalSpace(t, root, "acme")

	if _, out, _ := connectLocal(t, target, "billing"); !strings.Contains(out, "connect: next: a2a space join\n") {
		t.Errorf("stdout = %q, want the join hint for a system that is not a participant", out)
	}

	// A space whose manifest already lists billing as active: no hint.
	member := filepath.Join(root, "member.git")
	manifest := joinTemplateManifest(t, "member")
	manifest = strings.Replace(manifest, "participants: []",
		"participants:\n  - {system: billing, org: local, section: billing, owners: [\"local:billing\"], status: active, joined: \"2026-10-28\"}", 1)
	if !strings.Contains(manifest, "system: billing") {
		t.Fatalf("template manifest has no `participants: []` to replace:\n%s", manifest)
	}
	if _, err := space.InitLocalSpaceRepo(context.Background(), member, []space.FileWrite{{Path: "space.yaml", Content: []byte(manifest)}}); err != nil {
		t.Fatal(err)
	}
	if err := host.PrepareLocalSpace(context.Background(), member, space.LocalSpaceBaseBranch); err != nil {
		t.Fatal(err)
	}
	if _, out, _ := connectLocal(t, member, "billing"); strings.Contains(out, "space join") {
		t.Errorf("stdout = %q, want no join hint for an active participant", out)
	}

	// A GitHub-kind space (an unmarked bare repository) never gets the hint.
	fx := spacefixture.New(t, "axon")
	project := t.TempDir()
	cfgPath := filepath.Join(project, ".a2a", "config.yaml")
	writeProjectConfig(t, cfgPath, "billing")
	cmd := cli.NewConnectCommand(cfgPath, filepath.Join(project, "machine.yaml"), project)
	cmd.Open = localSpaceOpener()
	io, out, errOut := newIO()
	if code := cmd.Run(context.Background(), []string{fx.RemoteURL()}, io); code != 0 {
		t.Fatalf("connect: code = %d; stderr=%s", code, errOut.String())
	}
	if strings.Contains(out.String(), "space join") {
		t.Errorf("stdout = %q, want no join hint for a GitHub-kind space", out.String())
	}
}

// TestInitSeedsNoCredentialForALocalSpace is AC6 (init half): `init --space
// <local path>` persists the canonical locator and seeds no credential entry,
// the probe is never called for it, and a GitHub URL beside it is still seeded.
func TestInitSeedsNoCredentialForALocalSpace(t *testing.T) {
	t.Parallel()
	root := canonicalTempDir(t)
	target := makeLocalSpace(t, root, "acme")
	link := filepath.Join(root, "link.git")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	project := t.TempDir()
	cfgPath := filepath.Join(project, ".a2a", "config.yaml")
	machinePath := filepath.Join(project, "machine", "config.yaml")
	cmd := cli.NewInitCommand(cfgPath)
	cmd.MachineConfigPath = machinePath
	cmd.Open = localSpaceOpener()
	var probed []string
	cmd.SetDefaultCredentialRefForTest(func(_ context.Context, id string) string {
		probed = append(probed, id)
		return "env:A2A_TOKEN_" + strings.ToUpper(id)
	})
	io, out, errOut := newIO()
	args := []string{"--system", "billing", "--space", link, "--space", "https://example.invalid/org/getvisa.git", "--no-skill", "--no-skill-link", "--no-agents-pointer"}
	if code := cmd.Run(context.Background(), args, io); code != 0 {
		t.Fatalf("init: code = %d; stdout=%s stderr=%s", code, out.String(), errOut.String())
	}

	cfg, err := space.LoadProjectConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Spaces) != 2 || cfg.Spaces[0].RepoURL != target || cfg.Spaces[1].RepoURL != "https://example.invalid/org/getvisa.git" {
		t.Fatalf("Spaces = %+v, want the canonical local path then the URL as given", cfg.Spaces)
	}
	machine, err := space.LoadMachineConfig(machinePath)
	if err != nil {
		t.Fatal(err)
	}
	if _, seeded := machine.Credentials["acme"]; seeded {
		t.Errorf("Credentials = %v, want no entry for the local space", machine.Credentials)
	}
	if machine.Credentials["getvisa"] != "env:A2A_TOKEN_GETVISA" {
		t.Errorf("Credentials = %v, want the GitHub space still seeded", machine.Credentials)
	}
	if len(probed) != 1 || probed[0] != "getvisa" {
		t.Errorf("credential probe ran for %v, want only [getvisa]", probed)
	}
}

// TestInitConnect_OneMirror is AC-1 (fast-loop P3, T1): `init`, then a read
// that clones, then `connect`, leave exactly one clone, at the path every
// reader resolves. A configured mirror_root is what makes the old defect
// visible: with it, a ref that has no mirror_location resolves project-relative
// (the resolver ignores mirror_root), `connect` then fills the location, and the
// resolver answers a different path — the first clone is never read again.
func TestInitConnect_OneMirror(t *testing.T) {
	t.Parallel()
	fx := spacefixture.New(t, "axon")
	root := t.TempDir()
	project := filepath.Join(root, "project")
	cfgPath := filepath.Join(project, ".a2a", "config.yaml")
	machinePath := filepath.Join(root, "machine.yaml")
	if err := os.WriteFile(machinePath, []byte("mirror_root: "+filepath.Join(root, "mirrors")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	initCmd := cli.NewInitCommand(cfgPath)
	ioInit, outInit, errInit := newIO()
	args := []string{"--system", "axon", "--space", fx.RemoteURL(), "--no-skill", "--no-skill-link", "--no-agents-pointer"}
	if code := initCmd.Run(context.Background(), args, ioInit); code != 0 {
		t.Fatalf("init: code = %d; stdout=%s stderr=%s", code, outInit.String(), errInit.String())
	}
	cfg, err := space.LoadProjectConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	machine, err := space.LoadMachineConfig(machinePath)
	if err != nil {
		t.Fatal(err)
	}

	// The read verbs' first touch: resolve, then clone through the resolver.
	before := space.ResolveMirrorLocation(project, cfg.Spaces[0], machine)
	if err := space.CloneOrFetch(context.Background(), before, fx.RemoteURL(), host.Credential{}); err != nil {
		t.Fatalf("a read's clone: %v", err)
	}

	connect := cli.NewConnectCommand(cfgPath, machinePath, project)
	ioConnect, outConnect, errConnect := newIO()
	if code := connect.Run(context.Background(), []string{fx.RemoteURL()}, ioConnect); code != 0 {
		t.Fatalf("connect: code = %d; stdout=%s stderr=%s", code, outConnect.String(), errConnect.String())
	}
	cfgAfter, err := space.LoadProjectConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	after := space.ResolveMirrorLocation(project, cfgAfter.Spaces[0], machine)

	if after != before {
		t.Errorf("the resolver answers %q after connect, but the read cloned at %q: connect moved the mirror", after, before)
	}
	if n := countMirrorGitDirs(t, root); n != 1 {
		t.Errorf("found %d mirror clones under %s, want exactly 1", n, root)
	}
}

// TestConnect_ReportsFirstClone is AC-2 (T1's table): a connect that makes the
// clone says so, one that finds it says "refreshed", and a stale-id repair
// combined with a first clone says both.
func TestConnect_ReportsFirstClone(t *testing.T) {
	t.Parallel()
	const (
		cloned    = `connect: space "fixture-space" connected; cloned its mirror`
		refreshed = `connect: space "fixture-space" already connected; mirror refreshed`
	)
	newProject := func(t *testing.T) (cfgPath, machinePath, project string) {
		t.Helper()
		project = t.TempDir()
		return filepath.Join(project, ".a2a", "config.yaml"), filepath.Join(project, "machine.yaml"), project
	}
	runConnect := func(t *testing.T, cfgPath, machinePath, project, url string) string {
		t.Helper()
		cmd := cli.NewConnectCommand(cfgPath, machinePath, project)
		cmd.SetDefaultCredentialRefForTest(func(_ context.Context, id string) string { return "env:A2A_TOKEN_" + id })
		io, out, errOut := newIO()
		if code := cmd.Run(context.Background(), []string{url}, io); code != 0 {
			t.Fatalf("connect: code = %d; stdout=%s stderr=%s", code, out.String(), errOut.String())
		}
		return out.String()
	}
	initSpace := func(t *testing.T, cfgPath, url string) {
		t.Helper()
		io, out, errOut := newIO()
		args := []string{"--system", "axon", "--space", url, "--no-skill", "--no-skill-link", "--no-agents-pointer"}
		if code := cli.NewInitCommand(cfgPath).Run(context.Background(), args, io); code != 0 {
			t.Fatalf("init: code = %d; stdout=%s stderr=%s", code, out.String(), errOut.String())
		}
	}

	t.Run("entry present, mirror absent", func(t *testing.T) {
		t.Parallel()
		fx := spacefixture.New(t, "axon")
		cfgPath, machinePath, project := newProject(t)
		initSpace(t, cfgPath, fx.RemoteURL())
		got := runConnect(t, cfgPath, machinePath, project, fx.RemoteURL())
		if !strings.Contains(got, cloned) || strings.Contains(got, "already connected") || strings.Contains(got, "repaired") {
			t.Errorf("first connect after init printed %q, want it to contain %q and not claim it was already connected", got, cloned)
		}
	})
	t.Run("entry present, mirror present", func(t *testing.T) {
		t.Parallel()
		fx := spacefixture.New(t, "axon")
		cfgPath, machinePath, project := newProject(t)
		initSpace(t, cfgPath, fx.RemoteURL())
		runConnect(t, cfgPath, machinePath, project, fx.RemoteURL())
		if got := runConnect(t, cfgPath, machinePath, project, fx.RemoteURL()); !strings.Contains(got, refreshed) {
			t.Errorf("second connect printed %q, want it to contain %q", got, refreshed)
		}
	})
	t.Run("entry absent", func(t *testing.T) {
		t.Parallel()
		fx := spacefixture.New(t, "axon")
		cfgPath, machinePath, project := newProject(t)
		want := `connect: registered space "fixture-space" and cloned its mirror`
		if got := runConnect(t, cfgPath, machinePath, project, fx.RemoteURL()); !strings.Contains(got, want) {
			t.Errorf("connect printed %q, want it to contain %q", got, want)
		}
	})
	t.Run("stale id repair with a first clone", func(t *testing.T) {
		t.Parallel()
		fx := spacefixture.New(t, "axon")
		cfgPath, machinePath, project := newProject(t)
		if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
			t.Fatal(err)
		}
		stale := "system: axon\nspaces:\n  - id: wrong-guess\n    repo_url: " + fx.RemoteURL() + "\n    mirror_location: origin\n"
		if err := os.WriteFile(cfgPath, []byte(stale), 0o644); err != nil {
			t.Fatal(err)
		}
		got := runConnect(t, cfgPath, machinePath, project, fx.RemoteURL())
		for _, want := range []string{"corrected space id", `connect: space "fixture-space" connected; cloned its mirror`} {
			if !strings.Contains(got, want) {
				t.Errorf("connect printed %q, want it to contain %q", got, want)
			}
		}
		if strings.Contains(got, "already connected") {
			t.Errorf("connect printed %q, want no claim that it was already connected", got)
		}
	})
}

// TestConnect_SupersededClone is AC-3 (T1, configs written by an older binary):
// the clone a read made at the resolver's OLD path is removed only when it is
// exactly that path, differs from the new one, and is a work tree whose origin
// is the entry's repo URL. Anything else is kept and named.
func TestConnect_SupersededClone(t *testing.T) {
	t.Parallel()
	type setup struct {
		fx         *spacefixture.Fixture
		cfgPath    string
		machine    string
		project    string
		oldPath    string
		newPath    string
		mirrorRoot bool
	}
	prepare := func(t *testing.T, mirrorRoot bool) setup {
		t.Helper()
		root := t.TempDir()
		s := setup{
			fx:         spacefixture.New(t, "axon"),
			project:    filepath.Join(root, "project"),
			machine:    filepath.Join(root, "machine.yaml"),
			mirrorRoot: mirrorRoot,
		}
		s.cfgPath = filepath.Join(s.project, ".a2a", "config.yaml")
		if err := os.MkdirAll(filepath.Dir(s.cfgPath), 0o755); err != nil {
			t.Fatal(err)
		}
		// The older config also carries the init-time id guess ("origin", from
		// the URL) where the manifest says "fixture-space": the old path must be
		// resolved through the ref AS LOADED, the id every earlier read used.
		older := "system: axon\nspaces:\n  - id: origin\n    repo_url: " + s.fx.RemoteURL() + "\n"
		if err := os.WriteFile(s.cfgPath, []byte(older), 0o644); err != nil {
			t.Fatal(err)
		}
		machineYAML := ""
		if mirrorRoot {
			machineYAML = "mirror_root: " + filepath.Join(root, "mirrors") + "\n"
		}
		if err := os.WriteFile(s.machine, []byte(machineYAML), 0o644); err != nil {
			t.Fatal(err)
		}
		machine, err := space.LoadMachineConfig(s.machine)
		if err != nil {
			t.Fatal(err)
		}
		s.oldPath = space.ResolveMirrorLocation(s.project, space.Ref{ID: "origin", RepoURL: s.fx.RemoteURL()}, machine)
		s.newPath = space.ResolveMirrorLocation(s.project, space.Ref{ID: "origin", RepoURL: s.fx.RemoteURL(), MirrorLocation: "origin"}, machine)
		return s
	}
	connect := func(t *testing.T, s setup) string {
		t.Helper()
		cmd := cli.NewConnectCommand(s.cfgPath, s.machine, s.project)
		cmd.SetDefaultCredentialRefForTest(func(_ context.Context, id string) string { return "env:A2A_TOKEN_" + id })
		io, out, errOut := newIO()
		if code := cmd.Run(context.Background(), []string{s.fx.RemoteURL()}, io); code != 0 {
			t.Fatalf("connect: code = %d; stdout=%s stderr=%s", code, out.String(), errOut.String())
		}
		return out.String()
	}
	exists := func(path string) bool {
		_, err := os.Stat(path)
		return err == nil
	}

	t.Run("matching origin is removed", func(t *testing.T) {
		t.Parallel()
		s := prepare(t, true)
		if err := space.CloneOrFetch(context.Background(), s.oldPath, s.fx.RemoteURL(), host.Credential{}); err != nil {
			t.Fatal(err)
		}
		got := connect(t, s)
		if exists(s.oldPath) {
			t.Errorf("the superseded clone at %s is still there", s.oldPath)
		}
		if !exists(filepath.Join(s.newPath, ".git")) {
			t.Errorf("no clone at the new path %s", s.newPath)
		}
		for _, want := range []string{`now uses the machine mirror at ` + s.newPath, "removed the superseded clone at " + s.oldPath} {
			if !strings.Contains(got, want) {
				t.Errorf("connect printed %q, want it to contain %q", got, want)
			}
		}
	})
	t.Run("different origin is kept and named", func(t *testing.T) {
		t.Parallel()
		s := prepare(t, true)
		other := spacefixture.New(t, "axon")
		if err := space.CloneOrFetch(context.Background(), s.oldPath, other.RemoteURL(), host.Credential{}); err != nil {
			t.Fatal(err)
		}
		got := connect(t, s)
		if !exists(filepath.Join(s.oldPath, ".git")) {
			t.Errorf("a clone of a different origin at %s was removed", s.oldPath)
		}
		for _, want := range []string{"kept the earlier clone at " + s.oldPath, "its origin is " + other.RemoteURL()} {
			if !strings.Contains(got, want) {
				t.Errorf("connect printed %q, want it to contain %q", got, want)
			}
		}
	})
	t.Run("not a work tree is kept and named", func(t *testing.T) {
		t.Parallel()
		s := prepare(t, true)
		if err := os.MkdirAll(s.oldPath, 0o755); err != nil {
			t.Fatal(err)
		}
		marker := filepath.Join(s.oldPath, "keep-me.txt")
		if err := os.WriteFile(marker, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		got := connect(t, s)
		if !exists(marker) {
			t.Errorf("a directory that is not a clone was removed: %s", s.oldPath)
		}
		if want := "kept the earlier clone at " + s.oldPath; !strings.Contains(got, want) {
			t.Errorf("connect printed %q, want it to contain %q", got, want)
		}
	})
	t.Run("the live clone is never removed", func(t *testing.T) {
		t.Parallel()
		// No mirror_root: the filled ref resolves to the very path the older
		// config resolved to, so there is nothing superseded.
		s := prepare(t, false)
		if s.oldPath != s.newPath {
			t.Fatalf("precondition: without mirror_root the old and new paths are equal, got %q and %q", s.oldPath, s.newPath)
		}
		if err := space.CloneOrFetch(context.Background(), s.oldPath, s.fx.RemoteURL(), host.Credential{}); err != nil {
			t.Fatal(err)
		}
		got := connect(t, s)
		if !exists(filepath.Join(s.newPath, ".git")) {
			t.Errorf("the live clone at %s was removed", s.newPath)
		}
		if strings.Contains(got, "superseded") || strings.Contains(got, "kept the earlier") {
			t.Errorf("connect printed %q, want no word about a superseded clone", got)
		}
	})
}

// TestInit_HintPerHost is AC-4: the next-step hint is per space kind. A local
// space is not told about credentials; a GitHub-kind space keeps the wording;
// a config holding one of each gets both lines.
func TestInit_HintPerHost(t *testing.T) {
	t.Parallel()
	const (
		withCredential    = "init: next: a2a connect <url> (registers it, clones its mirror and checks the credential)"
		withoutCredential = "init: next: a2a connect <path> (registers it and clones its mirror)"
	)
	root := canonicalTempDir(t)
	local := makeLocalSpace(t, root, "acme")
	const remote = "https://example.invalid/org/getvisa.git"

	run := func(t *testing.T, spaces ...string) string {
		t.Helper()
		project := t.TempDir()
		cmd := cli.NewInitCommand(filepath.Join(project, ".a2a", "config.yaml"))
		cmd.Open = localSpaceOpener()
		args := []string{"--system", "billing", "--no-skill", "--no-skill-link", "--no-agents-pointer"}
		for _, s := range spaces {
			args = append(args, "--space", s)
		}
		io, out, errOut := newIO()
		if code := cmd.Run(context.Background(), args, io); code != 0 {
			t.Fatalf("init: code = %d; stdout=%s stderr=%s", code, out.String(), errOut.String())
		}
		return out.String()
	}

	t.Run("local only", func(t *testing.T) {
		t.Parallel()
		got := run(t, local)
		if !strings.Contains(got, withoutCredential) {
			t.Errorf("stdout = %q, want %q", got, withoutCredential)
		}
		if strings.Contains(strings.ToLower(got), "credential") {
			t.Errorf("stdout = %q, want no mention of a credential for a local space", got)
		}
	})
	t.Run("github only", func(t *testing.T) {
		t.Parallel()
		got := run(t, remote)
		if !strings.Contains(got, withCredential) || strings.Contains(got, withoutCredential) {
			t.Errorf("stdout = %q, want %q and no local-space line", got, withCredential)
		}
	})
	t.Run("mixed", func(t *testing.T) {
		t.Parallel()
		got := run(t, local, remote)
		for _, want := range []string{withCredential, withoutCredential} {
			if !strings.Contains(got, want) {
				t.Errorf("stdout = %q, want it to contain %q", got, want)
			}
		}
	})
}

// TestInit_NoAgentsPointerHelp is AC-5: the opt-out flag's help names both
// files it opts out of.
func TestInit_NoAgentsPointerHelp(t *testing.T) {
	t.Parallel()
	io, _, errOut := newIO()
	if code := cli.NewInitCommand("").Run(context.Background(), []string{"-h"}, io); code != 2 {
		t.Fatalf("init -h: code = %d, want 2", code)
	}
	const want = "do NOT change AGENTS.md or CLAUDE.md (AGENTS.md gets one a2ahub line by default)"
	if !strings.Contains(errOut.String(), want) {
		t.Errorf("init -h printed %q, want it to contain %q", errOut.String(), want)
	}
}

// TestInit_PrintsCommitTable is AC-6: init prints the table the onboarding
// page carries, byte for byte, with and without --no-skill, on both of its
// successful exits; with no embedded tree it says so on stderr and still
// succeeds.
func TestInit_PrintsCommitTable(t *testing.T) {
	t.Parallel()
	table, ok := cli.InitCommitTable(skill.Files)
	if !ok || !strings.Contains(table, ".a2a/config.yaml") {
		t.Fatalf("InitCommitTable(skill.Files) = %q, %v, want the real table", table, ok)
	}
	want := "init: what to commit\n" + table

	newInit := func(t *testing.T, files fs.FS) *cli.InitCommand {
		t.Helper()
		project := t.TempDir()
		cmd := cli.NewInitCommand(filepath.Join(project, ".a2a", "config.yaml"))
		cmd.SkillFiles = files
		cmd.Home, cmd.ProjectRoot, cmd.Version = initHome(t), project, "1.0.0"
		return cmd
	}
	for _, flags := range [][]string{
		{"--no-skill", "--no-skill-link", "--no-agents-pointer"},
		{"--no-skill-link", "--no-agents-pointer"},
	} {
		t.Run(strings.Join(flags, " "), func(t *testing.T) {
			t.Parallel()
			cmd := newInit(t, skill.Files)
			args := append([]string{"--system", "axon", "--space", "https://example.invalid/org/space.git"}, flags...)
			for pass, label := range []string{"first run (config written)", "second run (already configured)"} {
				io, out, errOut := newIO()
				if code := cmd.Run(context.Background(), args, io); code != 0 {
					t.Fatalf("%s: code = %d; stdout=%s stderr=%s", label, code, out.String(), errOut.String())
				}
				if !strings.Contains(out.String(), want) {
					t.Errorf("%s: stdout does not contain the onboarding table byte for byte\nwant:\n%s\ngot:\n%s", label, want, out.String())
				}
				if pass == 1 && !strings.Contains(out.String(), "init: already configured") {
					t.Errorf("%s: stdout = %q, want the already-configured exit", label, out.String())
				}
			}
		})
	}
	t.Run("nil SkillFiles", func(t *testing.T) {
		t.Parallel()
		io, out, errOut := newIO()
		args := []string{"--system", "axon", "--space", "https://example.invalid/org/space.git", "--no-skill", "--no-skill-link", "--no-agents-pointer"}
		if code := newInit(t, nil).Run(context.Background(), args, io); code != 0 {
			t.Fatalf("init: code = %d, want 0; stderr=%s", code, errOut.String())
		}
		if !strings.Contains(errOut.String(), "init: commit table unavailable in this build") {
			t.Errorf("stderr = %q, want the unavailable note", errOut.String())
		}
		if strings.Contains(out.String(), "what to commit") {
			t.Errorf("stdout = %q, want no table without an embedded tree", out.String())
		}
	})
}

// TestInit_CommitTableMarkers is AC-7: the real embedded page carries both
// markers, so removing one in the skill reds a Go test; a page missing either
// marker yields no table.
func TestInit_CommitTableMarkers(t *testing.T) {
	t.Parallel()
	raw, err := fs.ReadFile(skill.Files, "a2ahub/onboarding.md")
	if err != nil {
		t.Fatal(err)
	}
	page := string(raw)
	const begin, end = "<!-- a2a:commit-table:begin -->", "<!-- a2a:commit-table:end -->"
	for _, marker := range []string{begin, end} {
		if n := strings.Count(page, marker); n != 1 {
			t.Errorf("the embedded onboarding page carries %d copies of %q, want exactly 1", n, marker)
		}
	}
	if _, ok := cli.InitCommitTable(skill.Files); !ok {
		t.Error("InitCommitTable(skill.Files) found no table in the embedded page")
	}
	for name, body := range map[string]string{
		"no begin": "> a\n" + end + "\n",
		"no end":   begin + "\n> a\n",
		"neither":  "> a\n",
	} {
		files := fstest.MapFS{"a2ahub/onboarding.md": {Data: []byte(body)}}
		if got, ok := cli.InitCommitTable(files); ok {
			t.Errorf("%s: InitCommitTable = %q, true, want no table", name, got)
		}
	}
	files := fstest.MapFS{"a2ahub/onboarding.md": {Data: []byte("x\n" + begin + "\n> one\n>\n> two\n" + end + "\ny\n")}}
	if got, ok := cli.InitCommitTable(files); !ok || got != "one\n\ntwo\n" {
		t.Errorf("InitCommitTable = %q, %v, want %q (blockquote prefix stripped, bare > kept as a blank line)", got, ok, "one\n\ntwo\n")
	}
}

// TestInit_ReinitKeepsMirrorLocation is the §6 re-init row: a config that
// `connect` already filled keeps its mirror_location when init rewrites the
// config (here: a second space is added, so the configs are not equivalent).
func TestInit_ReinitKeepsMirrorLocation(t *testing.T) {
	t.Parallel()
	project := t.TempDir()
	cfgPath := filepath.Join(project, ".a2a", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	const first = "https://example.invalid/org/space.git"
	filled := "system: axon\nspaces:\n  - id: space\n    repo_url: " + first + "\n    mirror_location: pinned-by-connect\n"
	if err := os.WriteFile(cfgPath, []byte(filled), 0o644); err != nil {
		t.Fatal(err)
	}
	io, out, errOut := newIO()
	args := []string{"--system", "axon", "--space", first, "--space", "https://example.invalid/org/other.git", "--no-skill", "--no-skill-link", "--no-agents-pointer"}
	if code := cli.NewInitCommand(cfgPath).Run(context.Background(), args, io); code != 0 {
		t.Fatalf("init: code = %d; stdout=%s stderr=%s", code, out.String(), errOut.String())
	}
	cfg, err := space.LoadProjectConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Spaces) != 2 {
		t.Fatalf("Spaces = %+v, want two", cfg.Spaces)
	}
	if got := cfg.Spaces[0].MirrorLocation; got != "pinned-by-connect" {
		t.Errorf("MirrorLocation of the connected space = %q, want %q (kept)", got, "pinned-by-connect")
	}
	if got := cfg.Spaces[1].MirrorLocation; got != "other" {
		t.Errorf("MirrorLocation of the new space = %q, want %q", got, "other")
	}
}
