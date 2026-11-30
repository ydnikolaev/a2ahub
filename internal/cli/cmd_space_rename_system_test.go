package cli_test

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/cache"
	"github.com/ydnikolaev/a2ahub/internal/host"
	"github.com/ydnikolaev/a2ahub/internal/space"
)

// renameSystemRows is a participant list in the shape `space join` writes, with
// billing the system whose repository runs the rename.
const renameSystemRows = leaveFlowRows

// renameSystemConsumes is billing's registry as `space join` writes it, plus one
// dependency and a comment the move must carry byte for byte.
const renameSystemConsumes = "schema: consumes/v1\n" +
	"system: billing   # the registry's owner\n" +
	"dependencies:\n" +
	"  - contract: XC-ag-web-feed\n" +
	"    major: 1\n" +
	"    since: 2026-10-05\n"

// renameSystemCommand is `space rename-system` wired as cmd/a2a wires it, run
// from billing's own repository, with billing's consumes.yaml in the mirror.
func renameSystemCommand(t *testing.T, manifest string, withConsumes bool) renameFixture {
	t.Helper()
	f := renameCommand(t, manifest)
	if withConsumes {
		writeSpaceMirrorFile(t, f.MirrorDir, "billing/consumes.yaml", renameSystemConsumes)
	}
	return f
}

// fakeArtifactReader is a hand-written double for the cache's passive snapshots.
type fakeArtifactReader struct {
	inbox, outbox, archive []cache.Item
	err                    error
}

func (f *fakeArtifactReader) InboxSnapshot(context.Context, bool) ([]cache.Item, error) {
	return f.inbox, f.err
}

func (f *fakeArtifactReader) OutboxSnapshot(context.Context) ([]cache.Item, error) {
	return f.outbox, f.err
}

func (f *fakeArtifactReader) ExchangeArchiveSnapshot(context.Context) ([]cache.Item, error) {
	return f.archive, f.err
}

// TestSpaceRenameSystemLandsOneWriteWithTheParticipantAndItsRegistry: one
// space.yaml write marked as space infrastructure and approved as G4, the
// participant moved to the new id and section with the old id in its
// previous_ids (whichever form the entry and the list already have), every other
// line the rename does not own kept, the registry carried to the new section,
// and this repository's config healed in the same run.
func TestSpaceRenameSystemLandsOneWriteWithTheParticipantAndItsRegistry(t *testing.T) {
	t.Parallel()
	const blockBilling = "participants:\n" +
		"  - system: ag-web\n    org: local\n    section: ag-web\n    owners: [local:ag-web]\n    status: active\n    joined: 2026-10-01\n" +
		"  - system: billing   # the payer\n    org: local\n    section: billing\n    owners: [local:billing]\n    status: active   # registered second\n    joined: 2026-10-03\n"
	cases := []struct {
		name         string
		rows         string
		wantPrevious []string
		wantKept     string // a fragment the written manifest must still contain verbatim
		wantBlock    bool   // the old id is written as a block item
	}{
		{name: "a flow row becomes a block entry", rows: renameSystemRows, wantPrevious: []string{"billing"}, wantBlock: true},
		{name: "a block entry keeps its comments", rows: blockBilling, wantPrevious: []string{"billing"}, wantKept: "# registered second", wantBlock: true},
		{name: "a block list is extended (a chained rename)", rows: blockBilling + "    previous_ids:\n      - first   # the original name\n",
			wantPrevious: []string{"first", "billing"}, wantKept: "- first   # the original name", wantBlock: true},
		{name: "a one-line list is extended", rows: blockBilling + "    previous_ids: [first, second]  # history\n",
			wantPrevious: []string{"first", "second", "billing"}, wantKept: "# history"},
		{name: "an empty list is extended", rows: blockBilling + "    previous_ids: []\n", wantPrevious: []string{"billing"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := renameSystemCommand(t, leaveManifest(t, "gates: confirm", tc.rows), true)
			code, stdout, stderr := runSpace(t, f.SpaceCommand, "rename-system", "billing", "payments", "--approve")
			if code != 0 {
				t.Fatalf("code = %d; stdout=%q stderr=%q", code, stdout, stderr)
			}
			if len(f.funnel.calls) != 1 {
				t.Fatalf("funnel calls = %d, want one land", len(f.funnel.calls))
			}
			req := f.funnel.calls[0]
			if req.Verb != "space-rename-system" || req.System != "payments" || !req.AllowSpaceInfrastructure || !slices.Equal(req.ApprovedGates, []string{"G4"}) {
				t.Fatalf("request = %+v, want a G4-approved space-infrastructure write by the new id", req)
			}
			if len(req.Files) != 2 || req.Files[0].Path != "space.yaml" || req.Files[1].Path != "payments/consumes.yaml" {
				t.Fatalf("files = %+v, want space.yaml and payments/consumes.yaml", req.Files)
			}
			written, err := space.ParseManifest(req.Files[0].Content)
			if err != nil {
				t.Fatal(err)
			}
			var got *space.Participant
			for i := range written.Participants {
				if written.Participants[i].System == "payments" {
					got = &written.Participants[i]
				}
				if written.Participants[i].System == "billing" {
					t.Fatalf("the old id is still a current participant:\n%s", req.Files[0].Content)
				}
			}
			if got == nil || got.Section != "payments" || !slices.Equal(got.PreviousSystemIDs(), tc.wantPrevious) {
				t.Fatalf("participant = %+v, want payments/payments with previous %v\n%s", got, tc.wantPrevious, req.Files[0].Content)
			}
			if tc.wantBlock && !strings.Contains(string(req.Files[0].Content), "- billing") {
				t.Fatalf("previous_ids is not a block list naming billing:\n%s", req.Files[0].Content)
			}
			if tc.wantKept != "" && !strings.Contains(string(req.Files[0].Content), tc.wantKept) {
				t.Fatalf("the edit dropped %q:\n%s", tc.wantKept, req.Files[0].Content)
			}
			wantConsumes := strings.Replace(renameSystemConsumes, "system: billing ", "system: payments ", 1)
			if string(req.Files[1].Content) != wantConsumes {
				t.Fatalf("moved registry = %q, want %q", req.Files[1].Content, wantConsumes)
			}
			if !strings.Contains(stdout, "renamed billing to payments") {
				t.Fatalf("stdout = %q, want the rename reported", stdout)
			}
			if cfg := f.config(t); cfg.System != "payments" || len(cfg.Spaces) != 1 {
				t.Fatalf("config = %+v, want system payments and the space kept", cfg)
			}
		})
	}
}

// TestSpaceRenameSystemWithoutARegistryWritesOnlyTheManifest: a participant
// whose section has no consumes.yaml has nothing to carry.
func TestSpaceRenameSystemWithoutARegistryWritesOnlyTheManifest(t *testing.T) {
	t.Parallel()
	f := renameSystemCommand(t, leaveManifest(t, "gates: autonomous", renameSystemRows), false)
	code, stdout, stderr := runSpace(t, f.SpaceCommand, "rename-system", "billing", "payments")
	if code != 0 || len(f.funnel.calls) != 1 || len(f.funnel.calls[0].Files) != 1 || f.funnel.calls[0].Files[0].Path != "space.yaml" {
		t.Fatalf("code = %d calls = %+v; stdout=%q stderr=%q, want one space.yaml-only write", code, f.funnel.calls, stdout, stderr)
	}
}

// TestSpaceRenameSystemRewritesOnlyTheRenamedSystemsRoutes: a notification
// route scoped `for:` the old id follows it (the validator refuses an unknown
// `for:`), and a route for another system or for none is left as it is.
func TestSpaceRenameSystemRewritesOnlyTheRenamedSystemsRoutes(t *testing.T) {
	t.Parallel()
	manifest := leaveManifest(t, "gates: autonomous", renameSystemRows)
	manifest = strings.Replace(manifest, "notification_routes: []", "notification_routes:\n"+
		"  - channel: telegram\n    chat: \"-100111\"\n    events: [human-gate]\n    for: billing   # the payer\n"+
		"  - {channel: telegram, chat: \"-100222\", events: [blocking], for: billing}\n"+
		"  - channel: telegram\n    chat: \"-100333\"\n    events: [blocking]\n    for: ag-web\n"+
		"  - channel: telegram\n    chat: \"-100444\"\n    events: [blocking]\n", 1)
	f := renameSystemCommand(t, manifest, false)
	code, stdout, stderr := runSpace(t, f.SpaceCommand, "rename-system", "billing", "payments")
	if code != 0 || len(f.funnel.calls) != 1 {
		t.Fatalf("code = %d; stdout=%q stderr=%q", code, stdout, stderr)
	}
	written := string(f.funnel.calls[0].Files[0].Content)
	for _, want := range []string{"for: payments   # the payer", "for: payments}", "for: ag-web"} {
		if !strings.Contains(written, want) {
			t.Errorf("written manifest lacks %q:\n%s", want, written)
		}
	}
	if strings.Contains(written, "for: billing") {
		t.Errorf("a route still names the old id:\n%s", written)
	}
}

// TestSpaceRenameSystemDryRunListsEverythingAndChangesNothing: no approval is
// needed in a confirm space, nothing reaches the funnel, the config is
// byte-identical, and the report names the ids, the files, the artifacts that
// name the old id (from all three passive reads, once each, this space's only)
// and the members that must sync.
func TestSpaceRenameSystemDryRunListsEverythingAndChangesNothing(t *testing.T) {
	t.Parallel()
	f := renameSystemCommand(t, leaveManifest(t, "gates: confirm", renameSystemRows), true)
	f.Artifacts = &fakeArtifactReader{
		inbox:   []cache.Item{{Space: "acme", ID: "XQ-ag-web-1", From: "ag-web", To: []string{"billing"}}, {Space: "acme", ID: "XQ-other", From: "ag-web", To: []string{"agweb"}}},
		outbox:  []cache.Item{{Space: "acme", ID: "XQ-billing-2", From: "billing", To: []string{"ag-web"}}, {Space: "elsewhere", ID: "XQ-billing-3", From: "billing"}},
		archive: []cache.Item{{Space: "acme", ID: "XQ-ag-web-1", From: "ag-web", To: []string{"billing"}}, {Space: "acme", ID: "XC-billing-feed", From: "billing"}},
	}
	before, err := os.ReadFile(f.configPath)
	if err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := runSpace(t, f.SpaceCommand, "rename-system", "billing", "payments", "--dry-run")
	if code != 0 {
		t.Fatalf("code = %d; stdout=%q stderr=%q", code, stdout, stderr)
	}
	for _, want := range []string{
		"dry run — billing -> payments",
		"file changed: space.yaml",
		"file written: payments/consumes.yaml",
		"artifacts naming billing (3,", "XC-billing-feed, XQ-ag-web-1, XQ-billing-2",
		"next for ag-web: `a2a sync`", "next for agweb: `a2a sync`",
		"to apply: a2a space rename-system billing payments --approve",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, "XQ-billing-3") || strings.Contains(stdout, "XQ-other") {
		t.Errorf("an artifact of another space or one that does not name billing is listed:\n%s", stdout)
	}
	if len(f.funnel.calls) != 0 {
		t.Fatalf("a dry run reached the funnel: %+v", f.funnel.calls)
	}
	if after, err := os.ReadFile(f.configPath); err != nil || string(after) != string(before) {
		t.Fatalf("a dry run changed the config: %v\n%s", err, after)
	}
}

// TestSpaceRenameSystemDryRunSaysWhenTheArtifactsCannotBeRead: an unwired or
// failing reader is "could not be read", never "none" — a list that was not
// read is not an empty list.
func TestSpaceRenameSystemDryRunSaysWhenTheArtifactsCannotBeRead(t *testing.T) {
	t.Parallel()
	for name, reader := range map[string]func() *fakeArtifactReader{
		"no reader wired": func() *fakeArtifactReader { return nil },
		"a failing read":  func() *fakeArtifactReader { return &fakeArtifactReader{err: errors.New("cache is locked")} },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := renameSystemCommand(t, leaveManifest(t, "gates: confirm", renameSystemRows), false)
			if r := reader(); r != nil {
				f.Artifacts = r
			}
			code, stdout, stderr := runSpace(t, f.SpaceCommand, "rename-system", "billing", "payments", "--dry-run")
			if code != 0 || !strings.Contains(stdout, "artifacts naming billing: could not be read") || strings.Contains(stdout, "none (") {
				t.Fatalf("code = %d stdout = %q stderr = %q, want the read failure named", code, stdout, stderr)
			}
		})
	}
}

// TestSpaceRenameSystemRefusesAndAnswersWithoutWriting covers every path that
// ends before the funnel.
func TestSpaceRenameSystemRefusesAndAnswersWithoutWriting(t *testing.T) {
	t.Parallel()
	confirm := leaveManifest(t, "gates: confirm", renameSystemRows)
	autonomous := leaveManifest(t, "gates: autonomous", renameSystemRows)
	left := strings.Replace(autonomous, "status: active, joined: 2026-10-03", "status: left, joined: 2026-10-03", 1)
	renamed := strings.Replace(autonomous,
		"{system: billing, org: local, section: billing, owners: [local:billing], status: active, joined: 2026-10-03}",
		"{system: payments, org: local, section: payments, owners: [local:billing], status: active, joined: 2026-10-03, previous_ids: [billing]}", 1)
	carried := strings.Replace(autonomous, "owners: [local:ag-web], status: active, joined: 2026-10-01}", "owners: [local:ag-web], status: active, joined: 2026-10-01, previous_ids: [older]}", 1)
	cases := []struct {
		name        string
		manifest    string
		args        []string
		wantCode    int
		wantStdout  string
		wantStderr  string
		healsConfig bool // the answer is "already renamed", which also catches the config up
	}{
		{name: "no ids is a usage error", manifest: autonomous, args: []string{"rename-system"}, wantCode: 2, wantStderr: "usage: a2a space rename-system <old> <new>"},
		{name: "one id is a usage error", manifest: autonomous, args: []string{"rename-system", "billing"}, wantCode: 2, wantStderr: "usage: a2a space rename-system <old> <new>"},
		{name: "the same id is a usage error", manifest: autonomous, args: []string{"rename-system", "billing", "billing"}, wantCode: 2, wantStderr: "usage: a2a space rename-system <old> <new>"},
		{name: "another system's repository", manifest: autonomous, args: []string{"rename-system", "ag-web", "web"}, wantCode: 1, wantStderr: "only the renamed system renames itself"},
		{name: "a system that is not a participant", manifest: autonomous, args: []string{"rename-system", "nobody", "somebody"}, wantCode: 1, wantStderr: "only the renamed system renames itself"},
		{name: "a left participant", manifest: left, args: []string{"rename-system", "billing", "payments"}, wantCode: 1, wantStderr: "has left acme"},
		{name: "an id that is not an id", manifest: autonomous, args: []string{"rename-system", "billing", "Not_An_ID"}, wantCode: 1, wantStderr: "is not a system id"},
		{name: "an id another participant holds", manifest: autonomous, args: []string{"rename-system", "billing", "ag-web"}, wantCode: 1, wantStderr: `"ag-web" is already one of ag-web's participants`},
		{name: "an id another participant carried", manifest: carried, args: []string{"rename-system", "billing", "older"}, wantCode: 1, wantStderr: "a previous id of one"},
		{name: "another space is refused", manifest: autonomous, args: []string{"rename-system", "billing", "payments", "--space", "other"}, wantCode: 1, wantStderr: `unknown space "other"`},
		{name: "already renamed is answered, not rewritten", manifest: renamed, args: []string{"rename-system", "billing", "payments"},
			wantStdout: "already renamed: billing is now payments (previously billing)", healsConfig: true},
		{name: "a malformed previous_ids that cannot be added to", manifest: strings.Replace(autonomous, "joined: 2026-10-03}", "joined: 2026-10-03, previous_ids: nope}", 1),
			args: []string{"rename-system", "billing", "payments"}, wantCode: 1, wantStderr: "is not a list"},
		{name: "a confirm space needs --approve (G4)", manifest: confirm, args: []string{"rename-system", "billing", "payments"}, wantCode: 1,
			wantStderr: "POL-029: G4 requires --approve in a confirm space"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := renameSystemCommand(t, tc.manifest, true)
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

// TestSpaceRenameSystemRefusesAHostedSpace: refused by the host's declared
// capabilities, not by the shape of its URL, before the manifest is read.
func TestSpaceRenameSystemRefusesAHostedSpace(t *testing.T) {
	t.Parallel()
	funnel := &fakeSubmitFunnel{}
	cmd := policyCommand(t, leaveManifest(t, "gates: default", renameSystemRows), host.Capabilities{OwnerIdentitySelfAsserted: true}, funnel)
	cmd.HostCfg.BaseBranch = "main"
	code, _, stderr := runSpace(t, cmd, "rename-system", "billing", "payments")
	if code != 1 || !strings.Contains(stderr, "is hosted, not on this machine") || len(funnel.calls) != 0 {
		t.Fatalf("code = %d stderr = %q calls = %d, want the hosted refusal", code, stderr, len(funnel.calls))
	}
}

// TestSpaceRenameSystemRefusesARegistryItCannotMove: a registry whose `system:`
// is not the old id, or a section that already holds the new id's registry, is
// named and nothing is written.
func TestSpaceRenameSystemRefusesARegistryItCannotMove(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		consumes, taken, want string
	}{
		"a registry that names another system":  {consumes: "schema: consumes/v1\nsystem: someone-else\ndependencies: []\n", want: "no top-level `system: billing` line"},
		"a registry already at the new section": {consumes: renameSystemConsumes, taken: "schema: consumes/v1\nsystem: payments\ndependencies: []\n", want: "payments/consumes.yaml already exists"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := renameSystemCommand(t, leaveManifest(t, "gates: autonomous", renameSystemRows), false)
			writeSpaceMirrorFile(t, f.MirrorDir, "billing/consumes.yaml", tc.consumes)
			if tc.taken != "" {
				writeSpaceMirrorFile(t, f.MirrorDir, "payments/consumes.yaml", tc.taken)
			}
			code, _, stderr := runSpace(t, f.SpaceCommand, "rename-system", "billing", "payments")
			if code != 1 || !strings.Contains(stderr, tc.want) || len(f.funnel.calls) != 0 {
				t.Fatalf("code = %d stderr = %q calls = %d, want a refusal naming %q", code, stderr, len(f.funnel.calls), tc.want)
			}
		})
	}
}

// TestSpaceRenameSystemIsIdempotentAfterTheLandHealed: a second run from the
// healed repository (config already the new id) answers "already renamed" and
// changes nothing; a run whose land succeeded but whose heal did not is caught
// up by the same answer.
func TestSpaceRenameSystemIsIdempotentAfterTheLandHealed(t *testing.T) {
	t.Parallel()
	renamed := strings.Replace(leaveManifest(t, "gates: autonomous", renameSystemRows),
		"{system: billing, org: local, section: billing, owners: [local:billing], status: active, joined: 2026-10-03}",
		"{system: payments, org: local, section: payments, owners: [local:billing], status: active, joined: 2026-10-03, previous_ids: [billing]}", 1)
	f := renameSystemCommand(t, renamed, false)

	// The land is on the space but this repository still says billing.
	code, stdout, stderr := runSpace(t, f.SpaceCommand, "rename-system", "billing", "payments")
	if code != 0 || !strings.Contains(stdout, "already renamed") || len(f.funnel.calls) != 0 {
		t.Fatalf("first run: code = %d stdout = %q stderr = %q calls = %d", code, stdout, stderr, len(f.funnel.calls))
	}
	if cfg := f.config(t); cfg.System != "payments" {
		t.Fatalf("config system = %q, want the heal to catch up", cfg.System)
	}
	// Now the repository says payments, as every later process sees it.
	before, _ := os.ReadFile(f.configPath)
	f.OwnSystem = "payments"
	code, stdout, stderr = runSpace(t, f.SpaceCommand, "rename-system", "billing", "payments")
	if code != 0 || !strings.Contains(stdout, "already renamed") || len(f.funnel.calls) != 0 {
		t.Fatalf("second run: code = %d stdout = %q stderr = %q calls = %d", code, stdout, stderr, len(f.funnel.calls))
	}
	if after, _ := os.ReadFile(f.configPath); string(after) != string(before) {
		t.Fatalf("the second run rewrote the config:\n%s", after)
	}
}

// TestSpaceRenameSystemSubmitFailureLeavesTheConfigAlone: a refused land must
// not heal the config, and the refusal says the verb is safe to repeat.
func TestSpaceRenameSystemSubmitFailureLeavesTheConfigAlone(t *testing.T) {
	t.Parallel()
	f := renameSystemCommand(t, leaveManifest(t, "gates: autonomous", renameSystemRows), true)
	f.funnel.err = errors.New("the land guard refused")
	before, _ := os.ReadFile(f.configPath)
	code, _, stderr := runSpace(t, f.SpaceCommand, "rename-system", "billing", "payments")
	if code != 1 || !strings.Contains(stderr, "the land guard refused") || !strings.Contains(stderr, "safe to repeat") {
		t.Fatalf("code = %d stderr = %q, want the refusal and the repeat hint", code, stderr)
	}
	if after, _ := os.ReadFile(f.configPath); string(after) != string(before) {
		t.Fatalf("a failed land changed the config:\n%s", after)
	}
}
