package cli_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/cli"
	"github.com/ydnikolaev/a2ahub/internal/space"
)

// leaveFlowRows is the shape `space join` writes: one flow row per
// participant. The two ids are fb-20261113-389684's case — one repository
// registered under a hyphenated and an unhyphenated id.
const leaveFlowRows = "participants:\n" +
	"  - {system: ag-web, org: local, section: ag-web, owners: [local:ag-web], status: active, joined: 2026-10-01}\n" +
	"  - {system: agweb, org: local, section: agweb, owners: [local:agweb], status: active, joined: 2026-10-02}\n" +
	"  - {system: billing, org: local, section: billing, owners: [local:billing], status: active, joined: 2026-10-03}\n"

// leaveBlockRows is the hand-written block form the manifest fixtures use.
const leaveBlockRows = "participants:\n" +
	"  - system: ag-web\n" +
	"    org: local\n" +
	"    section: ag-web\n" +
	"    owners: [local:ag-web]\n" +
	"    status: active   # registered first\n" +
	"    joined: 2026-10-01\n" +
	"  - system: billing\n" +
	"    org: local\n" +
	"    section: billing\n" +
	"    owners: [local:billing]\n" +
	"    status: active\n" +
	"    joined: 2026-10-03\n"

// leaveManifest is the template manifest under gates, with rows in place of
// the template's empty participant list.
func leaveManifest(t *testing.T, gates, rows string) string {
	t.Helper()
	m := policyManifest(t, gates)
	const empty = "participants: []"
	if !strings.Contains(m, empty) {
		t.Fatalf("template space.yaml no longer has a %q line:\n%s", empty, m)
	}
	return strings.Replace(m, empty, strings.TrimSuffix(rows, "\n"), 1)
}

// TestSpaceLeaveMarksOneParticipantLeft is fb-20261113-389684's verb: the
// participant's status becomes `left` in one validated space.yaml write, G4
// is judged under the tip's mode, exactly one line of the manifest changes,
// and the written manifest is one the validator's own resolver reads as that
// system having left — the read REF-006 refuses a new `to:` from.
func TestSpaceLeaveMarksOneParticipantLeft(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name         string
		manifest     string
		args         []string
		wantApproved []string
		wantLine     string
	}{
		{name: "a flow row in a confirm space, with --approve", manifest: leaveManifest(t, "gates: confirm", leaveFlowRows),
			args: []string{"leave", "ag-web", "--approve"}, wantApproved: []string{"G4"},
			wantLine: "  - {system: ag-web, org: local, section: ag-web, owners: [local:ag-web], status: left, joined: 2026-10-01}"},
		{name: "--approve before the system parses the same", manifest: leaveManifest(t, "gates: confirm", leaveFlowRows),
			args: []string{"leave", "--approve", "ag-web"}, wantApproved: []string{"G4"},
			wantLine: "  - {system: ag-web, org: local, section: ag-web, owners: [local:ag-web], status: left, joined: 2026-10-01}"},
		{name: "a block entry keeps its trailing comment", manifest: leaveManifest(t, "gates: autonomous", leaveBlockRows),
			args: []string{"leave", "ag-web"}, wantLine: "    status: left   # registered first"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			funnel := &fakeSubmitFunnel{}
			cmd := policyCommand(t, tc.manifest, spaceLocalCaps, funnel)
			code, stdout, stderr := runSpace(t, cmd, tc.args...)
			if code != 0 {
				t.Fatalf("code = %d; stdout=%q stderr=%q", code, stdout, stderr)
			}
			if !strings.Contains(stdout, "space leave: ag-web left acme") || !strings.Contains(stdout, "REF-006") {
				t.Fatalf("stdout = %q, want the status change and what it now refuses", stdout)
			}
			if strings.Contains(stdout, "CODEOWNERS") {
				t.Fatalf("a local space was told to edit CODEOWNERS: %q", stdout)
			}
			if len(funnel.calls) != 1 {
				t.Fatalf("funnel calls = %d, want 1", len(funnel.calls))
			}
			req := funnel.calls[0]
			if !slices.Equal(req.ApprovedGates, tc.wantApproved) {
				t.Fatalf("ApprovedGates = %v, want %v", req.ApprovedGates, tc.wantApproved)
			}
			if len(req.Files) != 1 || req.Files[0].Path != "space.yaml" || !req.AllowSpaceInfrastructure || req.Verb != "space-leave" {
				t.Fatalf("request = %+v, want one space.yaml write marked as space infrastructure", req)
			}
			got, want := strings.Split(string(req.Files[0].Content), "\n"), strings.Split(tc.manifest, "\n")
			if len(got) != len(want) {
				t.Fatalf("line count %d != %d:\n%s", len(got), len(want), req.Files[0].Content)
			}
			changed := 0
			for i := range got {
				if got[i] == want[i] {
					continue
				}
				changed++
				if got[i] != tc.wantLine {
					t.Fatalf("line %d = %q, want %q", i+1, got[i], tc.wantLine)
				}
			}
			if changed != 1 {
				t.Fatalf("%d lines changed, want exactly 1", changed)
			}

			written, err := space.ParseManifest(req.Files[0].Content)
			if err != nil {
				t.Fatal(err)
			}
			resolver := cli.NewMirrorResolver(t.TempDir(), written)
			if member, left := resolver.System("ag-web"); !member || !left {
				t.Fatalf("resolver reads ag-web as member=%v left=%v, want a departed member", member, left)
			}
			if member, left := resolver.System("billing"); !member || left {
				t.Fatalf("resolver reads billing as member=%v left=%v, want it untouched", member, left)
			}
		})
	}
}

// TestSpaceLeaveRefusesAndAnswersWithoutWriting covers every path that ends
// before the funnel: the confirm-space approval, an id the manifest does not
// list, a participant that already left, usage, and another space.
func TestSpaceLeaveRefusesAndAnswersWithoutWriting(t *testing.T) {
	t.Parallel()
	departed := strings.Replace(leaveFlowRows, "status: active, joined: 2026-10-01", "status: left, joined: 2026-10-01", 1)
	cases := []struct {
		name       string
		manifest   string
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{name: "a confirm space needs --approve (G4)", manifest: leaveManifest(t, "gates: confirm", leaveFlowRows),
			args: []string{"leave", "ag-web"}, wantCode: 1, wantStderr: "POL-029: G4 requires --approve in a confirm space"},
		{name: "an id the manifest does not list names the ones it does", manifest: leaveManifest(t, "gates: autonomous", leaveFlowRows),
			args: []string{"leave", "ag_web"}, wantCode: 1, wantStderr: "ag_web is not a participant of acme: space.yaml lists ag-web, agweb, billing"},
		{name: "a participant that already left is answered, not rewritten", manifest: leaveManifest(t, "gates: confirm", departed),
			args: []string{"leave", "ag-web"}, wantStdout: "space leave: ag-web already left acme\n"},
		{name: "no system is a usage error", manifest: leaveManifest(t, "gates: autonomous", leaveFlowRows),
			args: []string{"leave"}, wantCode: 2, wantStderr: "usage: a2a space leave <system>"},
		{name: "two systems is a usage error", manifest: leaveManifest(t, "gates: autonomous", leaveFlowRows),
			args: []string{"leave", "ag-web", "agweb"}, wantCode: 2, wantStderr: "usage: a2a space leave <system>"},
		{name: "another space is refused", manifest: leaveManifest(t, "gates: autonomous", leaveFlowRows),
			args: []string{"leave", "ag-web", "--space", "other"}, wantCode: 1, wantStderr: `unknown space "other"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			funnel := &fakeSubmitFunnel{}
			cmd := policyCommand(t, tc.manifest, spaceLocalCaps, funnel)
			code, stdout, stderr := runSpace(t, cmd, tc.args...)
			if code != tc.wantCode {
				t.Fatalf("code = %d, want %d; stdout=%q stderr=%q", code, tc.wantCode, stdout, stderr)
			}
			if tc.wantStdout != "" && stdout != tc.wantStdout {
				t.Fatalf("stdout = %q, want %q", stdout, tc.wantStdout)
			}
			if tc.wantStderr != "" && !strings.Contains(stderr, tc.wantStderr) {
				t.Fatalf("stderr = %q, want it to contain %q", stderr, tc.wantStderr)
			}
			if len(funnel.calls) != 0 {
				t.Fatalf("a write reached the funnel: %+v", funnel.calls)
			}
		})
	}
}

// TestSpaceLeaveOnAReviewedHostNamesTheOtherOffboardingSteps: on a host that
// reviews writes the status change is a pull request like any manifest
// change, --approve has no effect there, and the output names the two
// offboarding steps this verb does not perform.
func TestSpaceLeaveOnAReviewedHostNamesTheOtherOffboardingSteps(t *testing.T) {
	t.Parallel()
	manifest := leaveManifest(t, "gates: default", leaveFlowRows)

	funnel := &fakeSubmitFunnel{}
	code, stdout, stderr := runSpace(t, policyCommand(t, manifest, spaceReviewedCaps, funnel), "leave", "ag-web")
	if code != 0 || len(funnel.calls) != 1 {
		t.Fatalf("code = %d calls = %d; stdout=%q stderr=%q", code, len(funnel.calls), stdout, stderr)
	}
	if !strings.Contains(stdout, "revoke ag-web's credentials and remove its CODEOWNERS entry") {
		t.Fatalf("stdout = %q, want the remaining offboarding steps named", stdout)
	}

	funnel = &fakeSubmitFunnel{}
	code, _, stderr = runSpace(t, policyCommand(t, manifest, spaceReviewedCaps, funnel), "leave", "ag-web", "--approve")
	if code != 2 || !strings.Contains(stderr, "--approve has no effect here") || len(funnel.calls) != 0 {
		t.Fatalf("code = %d stderr = %q calls = %d, want the --approve refusal", code, stderr, len(funnel.calls))
	}
}

// TestSpaceJoinWarnsAboutANearDuplicateID is the second half of
// fb-20261113-389684: a join whose id differs from an active participant's
// only in case or separators says so, names the verb that retires the stale
// id, and still joins — two systems may legitimately spell alike.
func TestSpaceJoinWarnsAboutANearDuplicateID(t *testing.T) {
	t.Parallel()
	rows := "participants:\n" +
		"  - {system: Bill_ing, org: local, section: Bill_ing, owners: [local:Bill_ing], status: active, joined: 2026-10-01}\n" +
		"  - {system: bill-ing, org: local, section: bill-ing, owners: [local:bill-ing], status: left, joined: 2026-10-01}\n" +
		"  - {system: billings, org: local, section: billings, owners: [local:billings], status: active, joined: 2026-10-01}\n"
	funnel := &fakeSubmitFunnel{}
	cmd := policyCommand(t, leaveManifest(t, "gates: autonomous", rows), spaceLocalCaps, funnel)
	code, stdout, stderr := runSpace(t, cmd, "join")
	if code != 0 || len(funnel.calls) != 1 {
		t.Fatalf("code = %d calls = %d; stdout=%q stderr=%q", code, len(funnel.calls), stdout, stderr)
	}
	if !strings.Contains(stderr, "Bill_ing is already an active participant and differs from billing only in case or separators") ||
		!strings.Contains(stderr, "a2a space leave Bill_ing --approve") {
		t.Fatalf("stderr = %q, want the near-duplicate named with the verb that retires it", stderr)
	}
	if strings.Contains(stderr, "bill-ing") || strings.Contains(stderr, "billings") {
		t.Fatalf("stderr = %q, want neither a departed participant nor a different id named", stderr)
	}
}
