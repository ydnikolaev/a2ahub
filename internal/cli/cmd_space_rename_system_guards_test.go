package cli_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/cli"
	"github.com/ydnikolaev/a2ahub/internal/space"
	spacetemplate "github.com/ydnikolaev/a2ahub/space-template"
)

// ownersRows is a two-participant list whose billing entry carries `owners`
// exactly as given (block form, so the owners shape under test is the variable).
func ownersRows(owners string) string {
	return "participants:\n" +
		"  - system: ag-web\n    org: local\n    section: ag-web\n    owners: [local:ag-web]\n    status: active\n    joined: 2026-10-01\n" +
		"  - system: billing\n    org: local\n    section: billing\n" + owners + "    status: active\n    joined: 2026-10-03\n"
}

// TestSpaceRenameSystemFollowsTheRenamedParticipantsOwnerEntry: a local land
// authors as `local:<system>`, and V3 maps that author to a system through the
// participant's owners, so exactly the entry `local:<old>` becomes `local:<new>`
// — in every form the owners list can take — and no other owner moves.
func TestSpaceRenameSystemFollowsTheRenamedParticipantsOwnerEntry(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		manifest  string
		want      []string
		wantKept  string
		wantOther []string // ag-web's owners, which must not move
	}{
		{name: "a flow row", manifest: leaveManifest(t, "gates: autonomous", renameSystemRows), want: []string{"local:payments"}},
		{name: "an inline list with quotes, a login and a lookalike",
			manifest: leaveManifest(t, "gates: autonomous", ownersRows("    owners: ['local:billing', \"local:billing-2\", alice]   # who\n")),
			want:     []string{"local:payments", "local:billing-2", "alice"}, wantKept: "# who"},
		{name: "a block list with a comment",
			manifest: leaveManifest(t, "gates: autonomous", ownersRows("    owners:\n      - local:billing   # the land author\n      - local:billing-2\n      - alice\n")),
			want:     []string{"local:payments", "local:billing-2", "alice"}, wantKept: "# the land author"},
		{name: "no local entry to follow", manifest: leaveManifest(t, "gates: autonomous", ownersRows("    owners: [alice]\n")), want: []string{"alice"}},
		{name: "the entry of a participant that is not renamed stays", manifest: leaveManifest(t, "gates: autonomous", ownersRows("    owners: [local:billing, local:ag-web-2]\n")),
			want: []string{"local:payments", "local:ag-web-2"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := renameSystemCommand(t, tc.manifest, false)
			code, stdout, stderr := runSpace(t, f.SpaceCommand, "rename-system", "billing", "payments")
			if code != 0 || len(f.funnel.calls) != 1 {
				t.Fatalf("code = %d calls = %d; stdout=%q stderr=%q", code, len(f.funnel.calls), stdout, stderr)
			}
			content := f.funnel.calls[0].Files[0].Content
			written, err := space.ParseManifest(content)
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range written.Participants {
				switch p.System {
				case "payments":
					if !slices.Equal(p.Owners, tc.want) {
						t.Fatalf("payments owners = %v, want %v\n%s", p.Owners, tc.want, content)
					}
				case "ag-web":
					if !slices.Equal(p.Owners, []string{"local:ag-web"}) {
						t.Fatalf("ag-web owners moved to %v\n%s", p.Owners, content)
					}
				}
			}
			if tc.wantKept != "" && !strings.Contains(string(content), tc.wantKept) {
				t.Fatalf("the edit dropped %q:\n%s", tc.wantKept, content)
			}
			// What V3 resolves for the renamed system's local land.
			if system, ok := written.SystemForLogin("local:payments"); tc.want[0] == "local:payments" && (!ok || system != "payments") {
				t.Fatalf("SystemForLogin(local:payments) = %q, %v, want payments", system, ok)
			}
		})
	}
}

// TestSpaceRenameSystemHealsOnlyAMergedLand: the config follows the space, so it
// follows only a rename this call saw merged. Any other state prints the state
// and leaves the config, and `a2a sync` repeats the heal once the PR merged.
func TestSpaceRenameSystemHealsOnlyAMergedLand(t *testing.T) {
	t.Parallel()
	for _, state := range []space.WriteState{space.WriteStatePendingMerge, space.WriteStateNeedsAttention, space.WriteStateOutcomeUnknown} {
		t.Run(string(state), func(t *testing.T) {
			t.Parallel()
			f := renameSystemCommand(t, leaveManifest(t, "gates: autonomous", renameSystemRows), true)
			f.funnel.result = space.WriteResult{State: state, PRNumber: 7, PRURL: "https://example.invalid/pr/7"}
			before, _ := os.ReadFile(f.configPath)
			code, stdout, stderr := runSpace(t, f.SpaceCommand, "rename-system", "billing", "payments")
			if code != 0 || !strings.Contains(stdout, "not merged yet (state "+string(state)+",") || strings.Contains(stdout, "renamed billing to payments") {
				t.Fatalf("code = %d stdout = %q stderr = %q, want the state printed and no rename claimed", code, stdout, stderr)
			}
			if after, _ := os.ReadFile(f.configPath); string(after) != string(before) {
				t.Fatalf("a land that did not merge changed the config:\n%s", after)
			}
		})
	}
}

// TestSpaceRenameHealsOnlyAMergedLand is the same rule for `a2a space rename`
// (the same defect, P5): a pending write must not move this repository's config
// to a space id the space has not taken.
func TestSpaceRenameHealsOnlyAMergedLand(t *testing.T) {
	t.Parallel()
	f := renameCommand(t, policyManifest(t, "gates: autonomous"))
	f.funnel.result = space.WriteResult{State: space.WriteStatePendingMerge, PRNumber: 7, PRURL: "https://example.invalid/pr/7"}
	before, _ := os.ReadFile(f.configPath)
	code, stdout, stderr := runSpace(t, f.SpaceCommand, "rename", "acme-core")
	if code != 0 || !strings.Contains(stdout, "not merged yet (state pending-merge,") || strings.Contains(stdout, "acme renamed to acme-core") {
		t.Fatalf("code = %d stdout = %q stderr = %q, want the state printed and no rename claimed", code, stdout, stderr)
	}
	if after, _ := os.ReadFile(f.configPath); string(after) != string(before) {
		t.Fatalf("a pending rename changed the config:\n%s", after)
	}
}

// TestSpaceRenameSystemRefusesAConfigSharedWithAnotherSpace: `.a2a/config.yaml`
// has one `system:` for every connected space, so a rename in one of them would
// leave the others on an id they never heard of. One line naming the other
// spaces, nothing written, the config untouched — also for a dry run, and also
// when the land is already on the space and only the heal is left.
func TestSpaceRenameSystemRefusesAConfigSharedWithAnotherSpace(t *testing.T) {
	t.Parallel()
	two := []space.Ref{{ID: "acme", RepoURL: "/origin/acme.git"}, {ID: "elsewhere", RepoURL: "/origin/elsewhere.git"}}
	autonomous := leaveManifest(t, "gates: autonomous", renameSystemRows)
	renamed := strings.Replace(autonomous,
		"{system: billing, org: local, section: billing, owners: [local:billing], status: active, joined: 2026-10-03}",
		"{system: payments, org: local, section: payments, owners: [local:payments], status: active, joined: 2026-10-03, previous_ids: [billing]}", 1)
	for name, tc := range map[string]struct {
		manifest string
		args     []string
	}{
		"the land":          {autonomous, []string{"rename-system", "billing", "payments"}},
		"a dry run":         {autonomous, []string{"rename-system", "billing", "payments", "--dry-run"}},
		"an already landed": {renamed, []string{"rename-system", "billing", "payments"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := renameCommand(t, tc.manifest, two...)
			before, _ := os.ReadFile(f.configPath)
			code, stdout, stderr := runSpace(t, f.SpaceCommand, tc.args...)
			if code != 1 || !strings.Contains(stderr, "elsewhere") || !strings.Contains(stderr, "shared by every space") || strings.Count(strings.TrimSpace(stderr), "\n") > 1 {
				t.Fatalf("code = %d stdout = %q stderr = %q, want one refusal naming elsewhere", code, stdout, stderr)
			}
			if len(f.funnel.calls) != 0 {
				t.Fatalf("a write reached the funnel: %+v", f.funnel.calls)
			}
			if after, _ := os.ReadFile(f.configPath); string(after) != string(before) {
				t.Fatalf("the config changed:\n%s", after)
			}
		})
	}
}

// TestSpaceRenameSystemRefusesATemplateTopLevelName: a participant's section is
// a top-level directory, so `decisions`, `vendored` and every other name the
// space template ships there are not ids. The reserved list is held equal to
// the embedded template's own top level.
func TestSpaceRenameSystemRefusesATemplateTopLevelName(t *testing.T) {
	t.Parallel()
	entries, err := fs.ReadDir(spacetemplate.Files, ".")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Fatal("the embedded space template has no top-level entries")
	}
	for _, e := range entries {
		if !space.ReservedTopLevelName(e.Name()) {
			t.Errorf("the space template ships %q at its top level and space.ReservedTopLevelName does not reserve it", e.Name())
		}
	}
	for _, id := range []string{"decisions", "vendored"} {
		t.Run(id, func(t *testing.T) {
			t.Parallel()
			f := renameSystemCommand(t, leaveManifest(t, "gates: autonomous", renameSystemRows), false)
			code, _, stderr := runSpace(t, f.SpaceCommand, "rename-system", "billing", id)
			if code != 1 || !strings.Contains(stderr, "top-level name every space has") || len(f.funnel.calls) != 0 {
				t.Fatalf("code = %d stderr = %q calls = %d, want a refusal naming the reserved top level", code, stderr, len(f.funnel.calls))
			}
		})
	}
}

// TestSpaceRenameSystemRegistryReadFailuresAreRefusedNotSkipped: an unreadable
// registry is not an absent one (carrying nothing would drop it silently), a
// blocked destination is not a free one, and the read is bounded.
func TestSpaceRenameSystemRegistryReadFailuresAreRefusedNotSkipped(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		prepare func(t *testing.T, mirror string)
		want    string
	}{
		"the old registry is a directory": {
			prepare: func(t *testing.T, mirror string) {
				if err := os.MkdirAll(filepath.Join(mirror, "billing", "consumes.yaml"), 0o755); err != nil {
					t.Fatal(err)
				}
			},
			want: "cannot read billing/consumes.yaml",
		},
		"the old registry is over the bound": {
			prepare: func(t *testing.T, mirror string) {
				writeSpaceMirrorFile(t, mirror, "billing/consumes.yaml", "schema: consumes/v1\nsystem: billing\n# "+strings.Repeat("x", 1<<20)+"\ndependencies: []\n")
			},
			want: "exceeds",
		},
		"the new section is a file": {
			prepare: func(t *testing.T, mirror string) {
				writeSpaceMirrorFile(t, mirror, "billing/consumes.yaml", renameSystemConsumes)
				writeSpaceMirrorFile(t, mirror, "payments", "not a directory\n")
			},
			want: "cannot tell whether payments/consumes.yaml already exists",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := renameSystemCommand(t, leaveManifest(t, "gates: autonomous", renameSystemRows), false)
			tc.prepare(t, f.MirrorDir)
			code, _, stderr := runSpace(t, f.SpaceCommand, "rename-system", "billing", "payments")
			if code != 1 || !strings.Contains(stderr, tc.want) || len(f.funnel.calls) != 0 {
				t.Fatalf("code = %d stderr = %q calls = %d, want a refusal containing %q", code, stderr, len(f.funnel.calls), tc.want)
			}
		})
	}
}

// TestSpaceRenameSystemAnswersAChainedRenameWithTheCurrentID: billing became
// payments and payments became ledger; running the first rename again is not
// refused for an id it passed through — it says what billing is now, exits 0,
// writes nothing, and catches this repository's config up to the current id.
func TestSpaceRenameSystemAnswersAChainedRenameWithTheCurrentID(t *testing.T) {
	t.Parallel()
	chained := strings.Replace(leaveManifest(t, "gates: autonomous", renameSystemRows),
		"{system: billing, org: local, section: billing, owners: [local:billing], status: active, joined: 2026-10-03}",
		"{system: ledger, org: local, section: ledger, owners: [local:ledger], status: active, joined: 2026-10-03, previous_ids: [billing, payments]}", 1)
	f := renameSystemCommand(t, chained, false)
	code, stdout, stderr := runSpace(t, f.SpaceCommand, "rename-system", "billing", "payments")
	if code != 0 || !strings.Contains(stdout, "billing became payments and was renamed again since; it is now ledger") || len(f.funnel.calls) != 0 {
		t.Fatalf("code = %d stdout = %q stderr = %q calls = %d, want the chain answered", code, stdout, stderr, len(f.funnel.calls))
	}
	if cfg := f.config(t); cfg.System != "ledger" {
		t.Fatalf("config system = %q, want the current id ledger", cfg.System)
	}
}

// TestSpaceRenameSystemDryRunPrintsWhyTheCacheWasNotWired: a store that could
// not be built is reported with its cause, not as an empty artifact list.
func TestSpaceRenameSystemDryRunPrintsWhyTheCacheWasNotWired(t *testing.T) {
	t.Parallel()
	f := renameSystemCommand(t, leaveManifest(t, "gates: confirm", renameSystemRows), false)
	f.ArtifactsErr = os.ErrPermission
	code, stdout, stderr := runSpace(t, f.SpaceCommand, "rename-system", "billing", "payments", "--dry-run")
	if code != 0 || !strings.Contains(stdout, "could not be read (the cache is not available: permission denied)") {
		t.Fatalf("code = %d stdout = %q stderr = %q, want the cause printed", code, stdout, stderr)
	}
}

// landFunnelFake is a hand-written double for the funnel LandFunnelFor opens.
type landFunnelFake struct{ calls []space.SubmitRequest }

func (f *landFunnelFake) Submit(_ context.Context, req space.SubmitRequest) (space.WriteResult, error) {
	f.calls = append(f.calls, req)
	return space.WriteResult{State: space.WriteStateMerged, PRNumber: 1, PRURL: "https://example.invalid/pr/1"}, nil
}

// TestSpaceRenameSystemLandsThroughTheFunnelOfTheNewID: the land carries the
// rewrite of `local:<old>` to `local:<new>`, and V3 maps a land's author through
// the owners of the manifest that land carries, so the host that authors it must
// be opened as the NEW id. An id the funnel cannot be opened for refuses the verb
// before anything lands.
func TestSpaceRenameSystemLandsThroughTheFunnelOfTheNewID(t *testing.T) {
	t.Parallel()
	f := renameSystemCommand(t, leaveManifest(t, "gates: autonomous", renameSystemRows), false)
	landed := &landFunnelFake{}
	var openedAs []string
	f.LandFunnelFor = func(system string) (cli.SpaceSubmitFunnel, error) {
		openedAs = append(openedAs, system)
		return landed, nil
	}
	code, stdout, stderr := runSpace(t, f.SpaceCommand, "rename-system", "billing", "payments")
	if code != 0 || !slices.Equal(openedAs, []string{"payments"}) || len(landed.calls) != 1 || len(f.funnel.calls) != 0 {
		t.Fatalf("code = %d opened as %v; landed %d, base funnel %d; stdout=%q stderr=%q, want one land through the funnel opened as payments",
			code, openedAs, len(landed.calls), len(f.funnel.calls), stdout, stderr)
	}

	g := renameSystemCommand(t, leaveManifest(t, "gates: autonomous", renameSystemRows), false)
	g.LandFunnelFor = func(string) (cli.SpaceSubmitFunnel, error) { return nil, errors.New("no host for that id") }
	before, _ := os.ReadFile(g.configPath)
	code, _, stderr = runSpace(t, g.SpaceCommand, "rename-system", "billing", "payments")
	if code != 1 || !strings.Contains(stderr, "no host for that id") || len(g.funnel.calls) != 0 {
		t.Fatalf("code = %d stderr = %q calls = %d, want a refusal naming the cause and no land", code, stderr, len(g.funnel.calls))
	}
	if after, _ := os.ReadFile(g.configPath); string(after) != string(before) {
		t.Fatalf("the config changed:\n%s", after)
	}
}
