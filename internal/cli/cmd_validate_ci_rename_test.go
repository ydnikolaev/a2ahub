package cli

import (
	"strings"
	"testing"
)

// ciRenamedSpaceYAML is a space after `a2a space rename-system beta gamma`:
// gamma holds beta's section (previous_ids: [beta]), delta is a third member,
// and omega left carrying a previous id of its own. Spec 06 §11: the section
// moves with the id; a participant owns its own section and the sections of its
// previous ids, and a left participant's sections are owned by nobody.
const ciRenamedSpaceYAML = `schema: space/v1
space: getvisa
min_binary_version: 0.1.0
participants:
  - system: axon
    org: yura
    section: axon/
    owners: [ydnikolaev]
    status: active
    joined: 2026-07-28
  - system: gamma
    org: gamma
    section: gamma/
    owners: [misha-gh]
    status: active
    joined: 2026-07-28
    previous_ids: [beta]
  - system: delta
    org: delta
    section: delta/
    owners: [third-gh]
    status: active
    joined: 2026-07-28
  - system: omega
    org: omega
    section: omega/
    owners: [gone-gh]
    status: left
    joined: 2026-07-28
    previous_ids: [oldomega]
vendored: []
`

func ciAuthzCodes(rep ciReport) []string {
	var out []string
	for _, v := range rep.DiffAuthz {
		out = append(out, v.Code+" "+v.Path)
	}
	return out
}

// TestValidateCI_RenamedParticipantWritesUnderItsPreviousSection: gamma (once
// beta) authoring a new version of an artifact it wrote as beta, under beta/,
// is admitted — the path maps to gamma and `from: beta` is gamma's own previous
// id, not another system's.
func TestValidateCI_RenamedParticipantWritesUnderItsPreviousSection(t *testing.T) {
	t.Parallel()
	engine := ciEngine(t)
	rel := "beta/exchanges/XQ-beta-20260730-h2k8.md"
	root := ciRepo(t, ciRenamedSpaceYAML, map[string]string{
		rel: validQuestion("XQ-beta-20260730-h2k8", "beta", "axon"),
	})
	code, rep, errOut := runCI(t, engine, root, fakeGit(rel), "v3-pr", "deadbeef", "misha-gh")
	if code != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%s; report=%+v", code, errOut, rep)
	}
	if len(rep.DiffAuthz) != 0 {
		t.Fatalf("gamma writing beta/ must be admitted, got diff-authz %v", ciAuthzCodes(rep))
	}
	if len(rep.Artifacts) != 1 || rep.Artifacts[0].Result == nil || !rep.Artifacts[0].Result.Valid {
		t.Fatalf("the artifact under the previous id should be V2-valid, got %+v", rep.Artifacts)
	}
}

// TestValidateCI_AThirdMemberCannotWriteUnderARenamedSection: the previous id is
// not up for grabs. Another member writing under beta/ or gamma/ is refused with
// AUTHZ-001, and so is gamma's own owner writing into a third member's section.
func TestValidateCI_AThirdMemberCannotWriteUnderARenamedSection(t *testing.T) {
	t.Parallel()
	engine := ciEngine(t)
	for _, tc := range []struct{ name, author, path string }{
		{"a third member under the previous id", "third-gh", "beta/exchanges/x.yaml"},
		{"a third member under the current id", "third-gh", "gamma/exchanges/x.yaml"},
		{"another member under the previous id", "ydnikolaev", "beta/consumes.yaml"},
		{"the renamed member into a third member's section", "misha-gh", "delta/consumes.yaml"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := ciRepo(t, ciRenamedSpaceYAML, nil)
			code, rep, _ := runCI(t, engine, root, fakeGit(tc.path), "v3-pr", "deadbeef", tc.author)
			if code != 1 {
				t.Fatalf("exit = %d, want 1; report=%+v", code, rep)
			}
			if len(rep.DiffAuthz) != 1 || rep.DiffAuthz[0].Code != "AUTHZ-001" || rep.DiffAuthz[0].Path != tc.path {
				t.Fatalf("want one AUTHZ-001 on %s, got %v", tc.path, ciAuthzCodes(rep))
			}
		})
	}
}

// TestValidateCI_ALeftParticipantsSectionIsOwnedByNobody: a path under a
// participant that left, by its current id or one of its previous ids, is
// refused with AUTHZ-001 for every author — the left participant's own owner
// included (who maps to no member, so the refusal is CC-097's). Silence here would read an ownerless section as an unclaimed one.
func TestValidateCI_ALeftParticipantsSectionIsOwnedByNobody(t *testing.T) {
	t.Parallel()
	engine := ciEngine(t)
	for _, path := range []string{"omega/exchanges/x.yaml", "oldomega/exchanges/x.yaml", "omega/consumes.yaml"} {
		for _, author := range []string{"ydnikolaev", "misha-gh", "third-gh", "gone-gh"} {
			t.Run(author+" "+path, func(t *testing.T) {
				t.Parallel()
				root := ciRepo(t, ciRenamedSpaceYAML, nil)
				code, rep, _ := runCI(t, engine, root, fakeGit(path), "v3-pr", "deadbeef", author)
				if code != 1 {
					t.Fatalf("exit = %d, want 1; report=%+v", code, rep)
				}
				if len(rep.DiffAuthz) != 1 || rep.DiffAuthz[0].Code != "AUTHZ-001" {
					t.Fatalf("want one AUTHZ-001 for %s writing %s, got %v", author, path, ciAuthzCodes(rep))
				}
				// A left participant's owner maps to no member at all (CC-097, no path);
				// every other author is refused on the path itself.
				if author != "gone-gh" && rep.DiffAuthz[0].Path != path {
					t.Fatalf("want the refusal on %s for %s, got %v", path, author, ciAuthzCodes(rep))
				}
			})
		}
	}
	// And the message names why, for the one a member would otherwise read as a typo.
	root := ciRepo(t, ciRenamedSpaceYAML, nil)
	_, rep, _ := runCI(t, engine, root, fakeGit("oldomega/x.yaml"), "v3-pr", "deadbeef", "misha-gh")
	if len(rep.DiffAuthz) != 1 || !strings.Contains(rep.DiffAuthz[0].Message, "left") {
		t.Fatalf("the refusal should say the participant left, got %+v", rep.DiffAuthz)
	}
}

// TestValidateCI_FullRepoAuditJudgesPreRenameArtifactsAsTheRenamedSystems: the
// full-repo audit walks beta/ (a previous id's section) and judges its
// artifacts as gamma's, so a document written as `from: beta` raises neither
// REF-005 nor REF-002; a document under beta/ claiming another system still does.
func TestValidateCI_FullRepoAuditJudgesPreRenameArtifactsAsTheRenamedSystems(t *testing.T) {
	t.Parallel()
	engine := ciEngine(t)
	own := "beta/exchanges/XQ-beta-20260730-h2k8.md"
	foreign := "beta/exchanges/XQ-beta-20260730-m4n5.md"
	root := ciRepo(t, ciRenamedSpaceYAML, map[string]string{
		own:     validQuestion("XQ-beta-20260730-h2k8", "beta", "axon"),
		foreign: validQuestion("XQ-beta-20260730-m4n5", "delta", "axon"),
	})
	_, rep, _ := runCI(t, engine, root, fakeGit(), "v3-full-repo", "", "")
	got := map[string][]string{}
	for _, a := range rep.Artifacts {
		if a.Result == nil {
			continue
		}
		for _, v := range a.Result.Violations {
			got[a.Path] = append(got[a.Path], v.Code)
		}
	}
	if len(got[own]) != 0 {
		t.Fatalf("a pre-rename artifact must audit clean, got %v", got[own])
	}
	if !strings.Contains(strings.Join(got[foreign], ","), "REF-005") {
		t.Fatalf("an artifact under beta/ claiming `from: delta` must still raise REF-005, got %v (artifacts: %v)", got[foreign], ciArtifactPaths(rep))
	}
}
