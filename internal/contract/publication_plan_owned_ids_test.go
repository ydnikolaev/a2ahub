package contract

import (
	"strings"
	"testing"
)

// TestPlanPublicationAcceptsAnIDMintedUnderAnOwnedPreviousSystem: after
// `a2a space rename-system beta gamma`, gamma publishes a new version of
// XC-beta-feed. The id keeps the system it was minted under, so planning accepts
// it only when the caller says gamma owns beta (data from the manifest), and
// refuses a system gamma does not own.
func TestPlanPublicationAcceptsAnIDMintedUnderAnOwnedPreviousSystem(t *testing.T) {
	t.Parallel()
	candidate := mustCandidateIntent(t, plannerDeclaredSnapshot("XC-beta-feed", "0.0.0", "json-schema-2020-12", nil))
	input := func(owned ...string) PublicationInput {
		return PublicationInput{
			System: "gamma", OwnedIDSystems: owned, ContractID: "XC-beta-feed", Selector: "explicit:1.0.0",
			AuthoringFloor: "0.19.0", Candidate: candidate,
			CandidateSource: CandidateSource{Kind: CandidateSourceMirror, Location: "tree:feed", Fingerprint: "sha256:" + strings.Repeat("1", 64)},
			ContractRoot:    "beta/provides/feed",
		}
	}
	checker := &recordingCompatibilityChecker{result: CompatibilityResult{Verdict: CompatibilityCompatible}}

	plan, issues := PlanPublication(input("beta"), checker)
	assertNoIssues(t, issues)
	if plan.TargetVersion != "1.0.0" {
		t.Fatalf("plan target = %q, want 1.0.0", plan.TargetVersion)
	}

	for name, owned := range map[string][]string{"no owned ids": nil, "another system's id": {"delta"}} {
		plan, issues := PlanPublication(input(owned...), checker)
		if len(issues) == 0 || issues[0].Kind != IssueInvalidPublication || issues[0].Path != "contract" {
			t.Fatalf("%s: issues = %+v, want an %s issue at `contract`", name, issues, IssueInvalidPublication)
		}
		if plan.PlanDigest != "" {
			t.Fatalf("%s: a refused publication was planned: %q", name, plan.PlanDigest)
		}
	}
}
