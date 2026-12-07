package space

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/host"
	"github.com/ydnikolaev/a2ahub/testkit/spacefixture"
)

// writerPreviousRequest is a write by `system` of one file at path, carrying the
// previous ids the writer's manifest participant lists.
func writerPreviousRequest(t *testing.T, system, path string, previous []string, extra ...FileWrite) SubmitRequest {
	t.Helper()
	return writerPreviousRequestWithTip(t, system, path, previous, previous, extra...)
}

// writerPreviousRequestWithTip decouples what the request NAMES (supplied) from
// what the tip manifest LISTS for the writer (tip).
func writerPreviousRequestWithTip(t *testing.T, system, path string, supplied, tip []string, extra ...FileWrite) SubmitRequest {
	t.Helper()
	fx := spacefixture.New(t, system)
	layout, err := NewLayout(system)
	if err != nil {
		t.Fatalf("NewLayout: %v", err)
	}
	if len(tip) > 0 {
		listPreviousIDsAtTip(t, fx, system, tip)
	}
	req := newTestSubmitRequest(fx, system, layout)
	req.MinBinaryVersion = "0.19.0"
	req.Files = append([]FileWrite{{Path: path, Content: []byte("body\n")}}, extra...)
	req.WriterPreviousIDs = supplied
	return req
}

// manifestListingPreviousIDs is raw with `previous_ids` added to system's
// participant, the shape `a2a space rename-system` lands.
func manifestListingPreviousIDs(raw, system string, previous []string) string {
	anchor := "    section: " + system + "\n"
	return strings.Replace(raw, anchor, anchor+"    previous_ids: ["+strings.Join(previous, ", ")+"]\n", 1)
}

// listPreviousIDsAtTip lands, on the fixture's origin, a space.yaml whose
// participant `system` lists previous, and fetches it into system's clone: the
// tip manifest the funnel reads the writer's previous ids from.
func listPreviousIDsAtTip(t testing.TB, fx *spacefixture.Fixture, system string, previous []string) {
	t.Helper()
	dir := fx.Clone(system)
	path := filepath.Join(dir, "space.yaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(manifestListingPreviousIDs(string(raw), system, previous)), 0o644); err != nil {
		t.Fatal(err)
	}
	contractTestGit(t, dir, "add", "space.yaml")
	contractTestGit(t, dir, "commit", "-q", "-m", "rename: list previous ids")
	contractTestGit(t, dir, "push", "-q", "origin", "main")
}

func prepareWriterPrevious(req SubmitRequest) (PreparedSubmission, error) {
	return NewWriteFunnel(host.NewFakeHost(), testNoSubmitValidation{}, testBuild("0.19.0")).PrepareSubmission(
		context.Background(), req, testPreparationContext("0.19.0"))
}

func TestSectionOKAdmitsTheWritersPreviousSectionsAndNothingElse(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		system   string
		previous []string
		path     string
		want     bool
	}{
		{"own section", "gamma", []string{"beta"}, "gamma/exchanges/x.md", true},
		{"a previous section", "gamma", []string{"beta"}, "beta/events/2026/e.yaml", true},
		{"the previous section's root", "gamma", []string{"beta"}, "beta", true},
		{"a chained previous section", "delta", []string{"beta", "gamma"}, "beta/x", true},
		{"decisions", "gamma", []string{"beta"}, "decisions/D-1.md", true},
		{"another system's section", "gamma", []string{"beta"}, "axon/x", false},
		{"a prefix of a previous id is not it", "gamma", []string{"beta"}, "beta2/x", false},
		{"traversal through a previous section", "gamma", []string{"beta"}, "beta/../axon/x", false},
		{"no previous ids: the old section is someone else's", "gamma", nil, "beta/x", false},
		{"an empty previous id admits nothing", "gamma", []string{""}, "x", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := sectionOK(tc.system, tc.previous, tc.path); got != tc.want {
				t.Fatalf("sectionOK(%q, %v, %q) = %v, want %v", tc.system, tc.previous, tc.path, got, tc.want)
			}
		})
	}
}

// TestFunnelAdmitsAPathUnderTheWritersPreviousID is the guard at the funnel:
// gamma, which was beta, may write beta/x; delta, a third system, may write
// neither beta/x nor gamma/x; and with no previous ids the funnel behaves
// exactly as it always did.
func TestFunnelAdmitsAPathUnderTheWritersPreviousID(t *testing.T) {
	t.Parallel()

	if _, err := prepareWriterPrevious(writerPreviousRequest(t, "gamma", "beta/provides/feed/contract.md", []string{"beta"})); err != nil {
		t.Fatalf("gamma writing under its previous id beta/: %v", err)
	}
	for _, path := range []string{"beta/x.md", "gamma/x.md"} {
		_, err := prepareWriterPrevious(writerPreviousRequest(t, "delta", path, nil))
		if !errors.Is(err, ErrWrongSection) {
			t.Fatalf("delta writing %s: error = %v, want ErrWrongSection", path, err)
		}
	}
	// delta's own previous ids are its own: it gains nothing over beta/gamma it
	// was never called.
	if _, err := prepareWriterPrevious(writerPreviousRequest(t, "delta", "gamma/x.md", []string{"epsilon"})); !errors.Is(err, ErrWrongSection) {
		t.Fatalf("delta with previous [epsilon] writing gamma/x.md: error = %v, want ErrWrongSection", err)
	}
	// Empty previous ids: the old section is refused, exactly as before.
	if _, err := prepareWriterPrevious(writerPreviousRequest(t, "gamma", "beta/x.md", nil)); !errors.Is(err, ErrWrongSection) {
		t.Fatalf("gamma without previous ids writing beta/x.md: error = %v, want ErrWrongSection", err)
	}
	// The rename's own shape: space.yaml (infrastructure) plus the moved registry
	// under the new section, by the new system.
	req := writerPreviousRequest(t, "gamma", "gamma/consumes.yaml", nil, FileWrite{Path: "space.yaml", Content: []byte("space: s\n")})
	req.AllowSpaceInfrastructure = true
	if _, err := prepareWriterPrevious(req); err != nil {
		t.Fatalf("space.yaml plus gamma/consumes.yaml by gamma: %v", err)
	}
}

// TestWriterPreviousIDsAreFrozenIntoThePreparedWrite: an empty set leaves the
// digest byte-identical to a write that never had the field, a non-empty one
// changes it, the journal carries it, and a journal edited to drop it (so the
// frozen path would no longer be the writer's) is refused on decode.
func TestWriterPreviousIDsAreFrozenIntoThePreparedWrite(t *testing.T) {
	t.Parallel()

	// One request, so the remote identity (a per-fixture path) is the same in all.
	// Its fixture's manifest lists beta as gamma's previous id.
	base := writerPreviousRequest(t, "gamma", "gamma/x.md", []string{"beta"})
	digestWith := func(previous []string) string {
		req := base
		req.WriterPreviousIDs = previous
		prepared, err := prepareWriterPrevious(req)
		if err != nil {
			t.Fatal(err)
		}
		return prepared.data.preparedDigest
	}
	plain := digestWith(nil)
	if got := digestWith([]string{}); got != plain {
		t.Fatalf("an empty previous-id list changed the digest: %s vs %s", plain, got)
	}
	if got := digestWith([]string{"beta"}); got == plain {
		t.Fatal("the previous ids are not covered by the prepared digest")
	}

	beta, err := prepareWriterPrevious(writerPreviousRequest(t, "gamma", "beta/x.md", []string{"beta"}))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := EncodePreparedSubmissionJournal(beta)
	if err != nil {
		t.Fatalf("EncodePreparedSubmissionJournal: %v", err)
	}
	decoded, err := DecodePreparedSubmissionJournal(raw)
	if err != nil {
		t.Fatalf("DecodePreparedSubmissionJournal: %v", err)
	}
	if !slices.Equal(decoded.data.writerPreviousIDs, []string{"beta"}) || decoded.data.preparedDigest != beta.data.preparedDigest {
		t.Fatalf("round trip lost the set: %v / %s", decoded.data.writerPreviousIDs, decoded.data.preparedDigest)
	}
	if got := decoded.submitRequest(SubmissionRuntime{}).WriterPreviousIDs; !slices.Equal(got, []string{"beta"}) {
		t.Fatalf("the resumed request carries %v, want [beta]", got)
	}

	// The same bytes with the set removed re-check against the writer's own
	// section only: the digest no longer matches, and the frozen path is refused.
	stripped := beta
	stripped.data = clonePreparedData(beta.data)
	stripped.data.writerPreviousIDs = nil
	if err := stripped.verify(); !errors.Is(err, ErrWrongSection) {
		t.Fatalf("a prepared write whose previous ids were dropped: verify = %v, want ErrWrongSection", err)
	}
}

// TestWriterPreviousIDsAreValidatedAtEveryEntry: the set widens which sections a
// write may touch, so an entry that is not a system id, is the writer's own id,
// repeats, or names space infrastructure is refused where the request is
// validated, and a journal edited to carry one is refused on decode and resume.
func TestWriterPreviousIDsAreValidatedAtEveryEntry(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		previous []string
	}{
		{"not a system id", []string{"Not A System"}},
		{"a path", []string{"beta/x"}},
		{"the writer's own id", []string{"gamma"}},
		{"a duplicate", []string{"beta", "beta"}},
		{"decisions", []string{"decisions"}},
		{"a hyphen at the edge", []string{"-beta"}},
		{"a doubled hyphen", []string{"my--project"}},
		{"vendored", []string{"vendored"}},
		{"the workflow root", []string{".github"}},
		{"the manifest", []string{"space.yaml"}},
		{"the owners file", []string{"CODEOWNERS"}},
		{"a good entry before a bad one", []string{"beta", "vendored"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := prepareWriterPrevious(writerPreviousRequest(t, "gamma", "gamma/x.md", tc.previous))
			if !errors.Is(err, ErrPreparedInvalid) {
				t.Fatalf("previous %v: error = %v, want ErrPreparedInvalid", tc.previous, err)
			}
		})
	}
	if _, err := prepareWriterPrevious(writerPreviousRequest(t, "gamma", "gamma/x.md", []string{"beta", "alpha"})); err != nil {
		t.Fatalf("a clean chained set: %v", err)
	}
	// A hyphenated previous id is a valid entry: the system was renamed away
	// from `ideas-research`, and the section it wrote under is still its own.
	if _, err := prepareWriterPrevious(writerPreviousRequest(t, "gamma", "ideas-research/x.md", []string{"beta", "ideas-research"})); err != nil {
		t.Fatalf("a chained set with a hyphenated previous id: %v", err)
	}

	// The resume path judges the same set: a prepared write whose frozen set was
	// edited to name a reserved root is refused by verify, not trusted.
	good, err := prepareWriterPrevious(writerPreviousRequest(t, "gamma", "gamma/x.md", []string{"beta"}))
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]string{{"decisions"}, {"gamma"}, {"beta", "beta"}} {
		edited := good
		edited.data = clonePreparedData(good.data)
		edited.data.writerPreviousIDs = bad
		if err := edited.verify(); !errors.Is(err, ErrPreparedInvalid) && !errors.Is(err, ErrPreparedDigestMismatch) {
			t.Fatalf("a frozen set edited to %v: verify = %v, want a refusal", bad, err)
		}
	}
}

// preWriterPreviousIDsJournal is a prepared-write journal as written before the
// writer_previous_ids field existed: no such key anywhere, and a digest computed
// over a payload without it. It is a literal on purpose: a round trip of bytes
// the current encoder just produced cannot show that older bytes still decode.
const preWriterPreviousIDsJournal = `{"version":1,"payload":{"version":1,"target_identity":"acme/getvisa","observed_space_floor":"0.19.0","feature_floor":"0.19.0","schema_floor":"0.19.0","profile_floor":"0.19.0","producer_compatibility":"0.19.0","remote_identity_digest":"sha256:6ae0a877d574e75b5c5c2b6fafead4bb0329052d40762d47739a7083241a6e75","system":"gamma","verb":"submit","artifact_id":"XQ-gamma-20260721-k3f9","artifact_ids":null,"operation_key":"","mutations":[{"path":"gamma/x.md","operation":"write","bytes":"Ym9keQo=","expected_before_digest":"","expected_before_mode":"","contract_root":"","plan_digest":""}],"commit_message_base":"a2a(question): XQ-gamma-20260721-k3f9","commit_author_name":"a2a-axon","commit_author_email":"a2a-axon@a2ahub.invalid","repository":"acme/getvisa","head_branch":"a2a/gamma/submit/XQ-gamma-20260721-k3f9","base_branch":"main","base_commit_sha":"","pr_title":"a2a(question): XQ-gamma-20260721-k3f9","pr_body":"","allow_fork_fallback":false,"allow_space_infrastructure":false,"replace_orphan_branch":false},"prepared_digest":"sha256:1b2fd3003d500b886f86592f6cf12e4da7eb9ba4888870da6b7861ea5fa04544","recovery_json":"","recovery_digest":""}`

// TestPreJournalWriterPreviousIDsFixtureStillDecodes: that journal decodes, its
// frozen digest still verifies against a payload without the field, resubmission
// carries no previous ids, and it re-encodes to the identical bytes.
func TestPreJournalWriterPreviousIDsFixtureStillDecodes(t *testing.T) {
	t.Parallel()
	decoded, err := DecodePreparedSubmissionJournal([]byte(preWriterPreviousIDsJournal))
	if err != nil {
		t.Fatalf("decode a journal without the key: %v", err)
	}
	if len(decoded.data.writerPreviousIDs) != 0 || len(decoded.submitRequest(SubmissionRuntime{}).WriterPreviousIDs) != 0 {
		t.Fatalf("a journal without the key decoded to the set %v", decoded.data.writerPreviousIDs)
	}
	if err := decoded.verify(); err != nil {
		t.Fatalf("the pre-change digest no longer verifies: %v", err)
	}
	again, err := EncodePreparedSubmissionJournal(decoded)
	if err != nil || string(again) != preWriterPreviousIDsJournal {
		t.Fatalf("round trip changed the bytes (err %v):\n%s\n%s", err, preWriterPreviousIDsJournal, again)
	}
}

// TestResolveWriterPreviousIDsNamesAnUnreadableManifest: a write that leaves the
// writer's own section can only be legal through a previous id the manifest
// lists; when the manifest cannot be read the refusal carries that read error
// instead of reading as a plain "outside the section", and a write that stays
// in its own section never needs the manifest.
func TestResolveWriterPreviousIDsNamesAnUnreadableManifest(t *testing.T) {
	t.Parallel()
	candidate := SubmitRequest{System: "gamma", RepoDir: ""}

	_, err := resolveWriterPreviousIDs(t.Context(), candidate, PreparationContext{}, []Mutation{{Path: "beta/provides/feed/contract.md"}})
	if !errors.Is(err, ErrPreparedInvalid) || !errors.Is(err, ErrWrongSection) || !strings.Contains(err.Error(), "could not be read") || !strings.Contains(err.Error(), "no mirror to read the space manifest from") {
		t.Fatalf("err = %v, want ErrPreparedInvalid carrying the manifest read error", err)
	}

	owned, err := resolveWriterPreviousIDs(t.Context(), candidate, PreparationContext{}, []Mutation{{Path: "gamma/exchanges/x.md"}})
	if err != nil || owned != nil {
		t.Fatalf("an in-section write needs no manifest: owned=%v err=%v", owned, err)
	}
}
