package cli_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/ydnikolaev/a2ahub/internal/cache"
	"github.com/ydnikolaev/a2ahub/internal/cli"
	"github.com/ydnikolaev/a2ahub/internal/space"
)

// renameCommand is `space rename` wired as cmd/a2a wires it: the real manifest
// engine, a mirror carrying manifest, and a project config that connects the
// space as acme. It returns the command, the funnel, and the project's paths.
func renameCommand(t *testing.T, manifest string, configured ...space.Ref) (cmd renameFixture) {
	t.Helper()
	// A land that merged in this call: the state the config heal waits for. A
	// test of a land that has not merged sets funnel.result itself.
	cmd.funnel = &fakeSubmitFunnel{result: space.WriteResult{State: space.WriteStateMerged, PRNumber: 1, PRURL: "https://example.invalid/pr/1"}}
	cmd.SpaceCommand = policyCommand(t, manifest, spaceLocalCaps, cmd.funnel)
	dir := t.TempDir()
	cmd.configPath = filepath.Join(dir, ".a2a", "config.yaml")
	cmd.cacheDir = filepath.Join(dir, ".a2a", "cache")
	if len(configured) == 0 {
		configured = []space.Ref{{ID: "acme", RepoURL: "/origin/acme.git"}}
	}
	raw, err := yaml.Marshal(space.ProjectConfig{System: "billing", Spaces: configured})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(cmd.configPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cmd.configPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	cmd.ProjectConfigPath = cmd.configPath
	cmd.CacheDir = cmd.cacheDir
	cmd.HostCfg.BaseBranch = "main"
	cmd.HostCfg.RemoteURL = "/origin/acme.git"
	return cmd
}

type renameFixture struct {
	*cli.SpaceCommand
	funnel     *fakeSubmitFunnel
	configPath string
	cacheDir   string
}

func (f renameFixture) config(t *testing.T) space.ProjectConfig {
	t.Helper()
	cfg, err := space.LoadProjectConfig(f.configPath)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// TestSpaceRenameWritesTheNewIDAndKeepsTheOld: one space.yaml write marked as
// space infrastructure, G4 judged under the tip's mode, the old id appended to
// previous_ids in whichever form the manifest already has, and exactly the
// lines the rename owns changed.
func TestSpaceRenameWritesTheNewIDAndKeepsTheOld(t *testing.T) {
	t.Parallel()
	base := policyManifest(t, "gates: confirm")
	cases := []struct {
		name         string
		manifest     string
		wantPrevious []string
		wantExtra    string // a line the written manifest must still contain verbatim
	}{
		{name: "no previous_ids yet", manifest: base, wantPrevious: []string{"acme"}},
		{name: "a block list is extended", manifest: base + "previous_ids:\n  - first   # the original name\n", wantPrevious: []string{"first", "acme"}, wantExtra: "  - first   # the original name"},
		{name: "a one-line list is extended", manifest: base + "previous_ids: [first, second]  # history\n", wantPrevious: []string{"first", "second", "acme"}, wantExtra: "# history"},
		{name: "an empty list is extended", manifest: base + "previous_ids: []\n", wantPrevious: []string{"acme"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := renameCommand(t, tc.manifest)
			code, stdout, stderr := runSpace(t, f.SpaceCommand, "rename", "acme-core", "--approve")
			if code != 0 {
				t.Fatalf("code = %d; stdout=%q stderr=%q", code, stdout, stderr)
			}
			if len(f.funnel.calls) != 1 {
				t.Fatalf("funnel calls = %d, want 1", len(f.funnel.calls))
			}
			req := f.funnel.calls[0]
			if !slices.Equal(req.ApprovedGates, []string{"G4"}) || req.Verb != "space-rename" || !req.AllowSpaceInfrastructure ||
				len(req.Files) != 1 || req.Files[0].Path != "space.yaml" {
				t.Fatalf("request = %+v, want one G4-approved space.yaml infrastructure write", req)
			}
			written, err := space.ParseManifest(req.Files[0].Content)
			if err != nil {
				t.Fatal(err)
			}
			if written.Space != "acme-core" || !slices.Equal(written.PreviousSpaceIDs(), tc.wantPrevious) {
				t.Fatalf("written space = %q previous = %v, want acme-core / %v\n%s", written.Space, written.PreviousSpaceIDs(), tc.wantPrevious, req.Files[0].Content)
			}
			if tc.wantExtra != "" && !strings.Contains(string(req.Files[0].Content), tc.wantExtra) {
				t.Fatalf("the edit dropped %q:\n%s", tc.wantExtra, req.Files[0].Content)
			}
			if !strings.Contains(stdout, "acme renamed to acme-core") {
				t.Fatalf("stdout = %q, want the rename reported", stdout)
			}
			// The repository that made the rename is healed in the same run.
			cfg := f.config(t)
			if len(cfg.Spaces) != 1 || cfg.Spaces[0].ID != "acme-core" || cfg.Spaces[0].MirrorLocation != "acme" {
				t.Fatalf("config spaces = %+v, want the entry renamed with its mirror pinned to the old id", cfg.Spaces)
			}
		})
	}
}

// TestSpaceRenameDryRunListsEverythingAndChangesNothing: no approval is needed
// in a confirm space, nothing reaches the funnel, the config is byte-identical,
// and the report names the ids, participants, the one file, what is kept, the
// config entry and the per-member step.
func TestSpaceRenameDryRunListsEverythingAndChangesNothing(t *testing.T) {
	t.Parallel()
	f := renameCommand(t, leaveManifest(t, "gates: confirm", leaveFlowRows))
	before, err := os.ReadFile(f.configPath)
	if err != nil {
		t.Fatal(err)
	}
	f.LookupEnv = func(name string) (string, bool) { return "secret-value", name == "A2A_TOKEN_ACME" }
	code, stdout, stderr := runSpace(t, f.SpaceCommand, "rename", "acme-core", "--dry-run")
	if code != 0 {
		t.Fatalf("code = %d; stdout=%q stderr=%q", code, stdout, stderr)
	}
	for _, want := range []string{
		"dry run — acme -> acme-core", "ag-web  section ag-web  active", "billing  section billing  active",
		"file changed: space.yaml", "not changed: artifacts, events", "the entry for acme becomes acme-core",
		"A2A_TOKEN_ACME is set", "next for ag-web: `a2a sync`", "to apply: a2a space rename acme-core --approve",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, "secret-value") {
		t.Fatalf("a credential value was printed:\n%s", stdout)
	}
	if len(f.funnel.calls) != 0 {
		t.Fatalf("a dry run reached the funnel: %+v", f.funnel.calls)
	}
	after, err := os.ReadFile(f.configPath)
	if err != nil || string(after) != string(before) {
		t.Fatalf("a dry run changed the config: %v\n%s", err, after)
	}
}

// TestSpaceRenameRefusesAndAnswersWithoutWriting covers every path that ends
// before the funnel.
func TestSpaceRenameRefusesAndAnswersWithoutWriting(t *testing.T) {
	t.Parallel()
	base := policyManifest(t, "gates: autonomous")
	renamed := strings.Replace(base, "space: acme", "space: acme-core", 1) + "previous_ids:\n  - acme\n"
	cases := []struct {
		name       string
		manifest   string
		configured []space.Ref
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
		// healsConfig: the answer is "already renamed", which also catches this
		// repository's config up (the one refusal-shaped path that writes).
		healsConfig bool
	}{
		{name: "no id is a usage error", manifest: base, args: []string{"rename"}, wantCode: 2, wantStderr: "usage: a2a space rename <new-id>"},
		{name: "two ids is a usage error", manifest: base, args: []string{"rename", "a", "b"}, wantCode: 2, wantStderr: "usage: a2a space rename <new-id>"},
		{name: "an id that is not an id", manifest: base, args: []string{"rename", "Not_An_ID"}, wantCode: 1, wantStderr: "is not a space id"},
		{name: "the template placeholder", manifest: base, args: []string{"rename", "<space-id>"}, wantCode: 1, wantStderr: "is not a space id"},
		{name: "the same id", manifest: base, args: []string{"rename", "acme"}, wantStdout: "already named acme"},
		{name: "a previous id", manifest: renamed + "  - older\n", args: []string{"rename", "older"}, wantCode: 1, wantStderr: "one of this space's previous ids"},
		{name: "an id another connected space holds", manifest: base,
			configured: []space.Ref{{ID: "acme", RepoURL: "/o/a"}, {ID: "taken", RepoURL: "/o/b"}},
			args:       []string{"rename", "taken"}, wantCode: 1, wantStderr: `already has a connected space named "taken"`},
		{name: "another space is refused", manifest: base, args: []string{"rename", "acme-core", "--space", "other"}, wantCode: 1, wantStderr: `unknown space "other"`},
		{name: "already renamed is answered, not rewritten", manifest: renamed, args: []string{"rename", "acme-core"}, wantStdout: "already renamed: the space is acme-core (previously acme)", healsConfig: true},
		{name: "a malformed previous_ids entry is judged by the engine (POL-027)", manifest: base + "previous_ids:\n  - Not_An_ID\n",
			args: []string{"rename", "acme-core"}, wantCode: 1, wantStderr: "POL-027"},
		{name: "previous_ids that is not a list cannot be added to", manifest: base + "previous_ids: nope\n",
			args: []string{"rename", "acme-core"}, wantCode: 1, wantStderr: "previous_ids"},
		{name: "a confirm space needs --approve (G4)", manifest: policyManifest(t, "gates: confirm"),
			args: []string{"rename", "acme-core"}, wantCode: 1, wantStderr: "POL-029: G4 requires --approve in a confirm space"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := renameCommand(t, tc.manifest, tc.configured...)
			before, _ := os.ReadFile(f.configPath)
			code, stdout, stderr := runSpace(t, f.SpaceCommand, tc.args...)
			if code != tc.wantCode {
				t.Fatalf("code = %d, want %d; stdout=%q stderr=%q", code, tc.wantCode, stdout, stderr)
			}
			if tc.wantStdout != "" && !strings.Contains(stdout, tc.wantStdout) {
				t.Fatalf("stdout = %q, want it to contain %q", stdout, tc.wantStdout)
			}
			if tc.wantStderr != "" && !strings.Contains(stderr, tc.wantStderr) {
				t.Fatalf("stderr = %q, want it to contain %q", stderr, tc.wantStderr)
			}
			if len(f.funnel.calls) != 0 {
				t.Fatalf("a write reached the funnel: %+v", f.funnel.calls)
			}
			if after, _ := os.ReadFile(f.configPath); !tc.healsConfig && string(after) != string(before) {
				t.Fatalf("a refused rename changed the config:\n%s", after)
			}
		})
	}
}

// TestSpaceRenameRefusesAHostedSpace: refused by the host's declared
// capabilities, not by the shape of its URL, before anything is read.
func TestSpaceRenameRefusesAHostedSpace(t *testing.T) {
	t.Parallel()
	funnel := &fakeSubmitFunnel{}
	cmd := policyCommand(t, policyManifest(t, "gates: default"), spaceReviewedCaps, funnel)
	cmd.HostCfg.BaseBranch = "main"
	code, _, stderr := runSpace(t, cmd, "rename", "acme-core")
	if code != 1 || !strings.Contains(stderr, "is hosted, not on this machine") || len(funnel.calls) != 0 {
		t.Fatalf("code = %d stderr = %q calls = %d, want the hosted refusal", code, stderr, len(funnel.calls))
	}
}

// TestSpaceRenameIsIdempotentAfterTheLandHealed: a second run, from the
// already-renamed manifest, finds the config already renamed and changes nothing
// — the rerun that follows a crash between the land and the heal also works,
// because the heal is repeated from the manifest's own previous_ids.
func TestSpaceRenameIsIdempotentAfterTheLandHealed(t *testing.T) {
	t.Parallel()
	base := policyManifest(t, "gates: autonomous")
	renamed := strings.Replace(base, "space: acme", "space: acme-core", 1) + "previous_ids:\n  - acme\n"
	f := renameCommand(t, renamed) // config still says acme: the land succeeded, the heal did not
	if err := os.MkdirAll(filepath.Join(f.cacheDir, "index"), 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		code, stdout, stderr := runSpace(t, f.SpaceCommand, "rename", "acme-core")
		if code != 0 || !strings.Contains(stdout, "already renamed") {
			t.Fatalf("run %d: code = %d; stdout=%q stderr=%q", i+1, code, stdout, stderr)
		}
		cfg := f.config(t)
		if len(cfg.Spaces) != 1 || cfg.Spaces[0].ID != "acme-core" || cfg.Spaces[0].MirrorLocation != "acme" {
			t.Fatalf("run %d: config spaces = %+v", i+1, cfg.Spaces)
		}
	}
	if len(f.funnel.calls) != 0 {
		t.Fatalf("a rerun reached the funnel: %+v", f.funnel.calls)
	}
}

// TestSpaceRenameCarriesPendingMarkersAndDropsTheProjection: the heal moves a
// pending write to the new id before the old id's marker goes, and removes the
// old read projection.
func TestSpaceRenameCarriesPendingMarkersAndDropsTheProjection(t *testing.T) {
	t.Parallel()
	f := renameCommand(t, policyManifest(t, "gates: autonomous"))
	if err := cache.WriteMarker(f.cacheDir, "acme", cache.PendingMarker{ArtifactID: "Q-1", Branch: "a2a/q-1", PRNumber: 7, PRURL: "u", State: "pending-merge"}); err != nil {
		t.Fatal(err)
	}
	proj := filepath.Join(f.cacheDir, "index", "acme.proj")
	if err := os.MkdirAll(filepath.Dir(proj), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(proj, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, stdout, stderr := runSpace(t, f.SpaceCommand, "rename", "acme-core"); code != 0 {
		t.Fatalf("code = %d; stdout=%q stderr=%q", code, stdout, stderr)
	}
	moved, err := cache.ReadMarker(f.cacheDir, "acme-core", "Q-1")
	if err != nil || moved.PRNumber != 7 || moved.Branch != "a2a/q-1" {
		t.Fatalf("marker under the new id = %+v, %v", moved, err)
	}
	if left, err := cache.ReadMarkers(f.cacheDir, "acme"); err != nil || len(left) != 0 {
		t.Fatalf("markers left under the old id = %+v, %v", left, err)
	}
	if _, err := os.Stat(proj); !os.IsNotExist(err) {
		t.Fatalf("the old projection survives: %v", err)
	}
}

// branchKeyedFunnel models the one property of the real funnel that rename
// branch keys depend on: a Submit whose branch already has an open PR resumes
// that PR (and here lands it), while a Submit on a fresh branch opens a new,
// unmerged one.
type branchKeyedFunnel struct {
	open  map[string]bool
	calls []space.SubmitRequest
}

func (f *branchKeyedFunnel) Submit(_ context.Context, req space.SubmitRequest) (space.WriteResult, error) {
	f.calls = append(f.calls, req)
	branch := space.BranchName(req.System, req.Verb, req.ArtifactID)
	if f.open[branch] {
		return space.WriteResult{State: space.WriteStateMerged, PRNumber: 1, PRURL: "https://example.invalid/pr/1"}, nil
	}
	f.open[branch] = true
	return space.WriteResult{State: space.WriteStatePendingMerge, PRNumber: len(f.open), PRURL: "https://example.invalid/pr/new"}, nil
}

// TestSpaceRenameBranchIsKeyedByTheNewIDToo: a leftover open PR of `rename acme
// foo` must not be resumed, landed and reported by a later `rename acme bar` —
// the config would be healed to bar while space.yaml says foo.
func TestSpaceRenameBranchIsKeyedByTheNewIDToo(t *testing.T) {
	t.Parallel()
	f := renameCommand(t, policyManifest(t, "gates: autonomous"))
	funnel := &branchKeyedFunnel{open: map[string]bool{}}
	f.Funnel = funnel

	if code, stdout, stderr := runSpace(t, f.SpaceCommand, "rename", "acme-foo"); code != 0 || !strings.Contains(stdout, "not merged yet") {
		t.Fatalf("first rename: code = %d; stdout=%q stderr=%q, want an open, unmerged PR", code, stdout, stderr)
	}
	code, stdout, stderr := runSpace(t, f.SpaceCommand, "rename", "acme-bar")
	if code != 0 || !strings.Contains(stdout, "not merged yet") || strings.Contains(stdout, "renamed to") {
		t.Fatalf("a rename to another id resumed the leftover PR: code = %d; stdout=%q stderr=%q", code, stdout, stderr)
	}
	if cfg := f.config(t); len(cfg.Spaces) != 1 || cfg.Spaces[0].ID != "acme" {
		t.Fatalf("config spaces = %+v, want the entry still named acme (nothing landed)", cfg.Spaces)
	}
	if len(funnel.calls) != 2 || funnel.calls[0].ArtifactID == funnel.calls[1].ArtifactID {
		t.Fatalf("the two renames share a branch key: %+v", funnel.calls)
	}

	// The same rename again IS the same operation: it resumes its own PR.
	if code, stdout, stderr := runSpace(t, f.SpaceCommand, "rename", "acme-foo"); code != 0 || !strings.Contains(stdout, "acme renamed to acme-foo") {
		t.Fatalf("re-running the same rename: code = %d; stdout=%q stderr=%q, want its own PR resumed", code, stdout, stderr)
	}
}
