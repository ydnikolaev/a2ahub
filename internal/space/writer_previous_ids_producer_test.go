package space

import (
	"errors"
	"slices"
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/fold"
)

func participantsWith(entries ...Participant) Manifest { return Manifest{Participants: entries} }

func renamedParticipant(system string, status fold.MembershipStatus, previous ...string) Participant {
	list := make([]any, 0, len(previous))
	for _, id := range previous {
		list = append(list, id)
	}
	return Participant{System: system, Section: system, Status: status, PreviousIDs: list}
}

// TestOwnedPreviousIDsIsTheOneSanitisedAccessor: the ids a system owns are its
// participant's previous ids minus anything that is not a system id, the system's
// own id, a reserved name, a repeat, or the CURRENT system of another participant.
func TestOwnedPreviousIDsIsTheOneSanitisedAccessor(t *testing.T) {
	t.Parallel()
	manifest := participantsWith(
		renamedParticipant("gamma", fold.MembershipMember, "beta", "beta", "gamma", "Not A System", "vendored", "axon", "alpha"),
		renamedParticipant("axon", fold.MembershipMember),
	)
	if got, want := manifest.OwnedPreviousIDs("gamma"), []string{"beta", "alpha"}; !slices.Equal(got, want) {
		t.Fatalf("OwnedPreviousIDs(gamma) = %v, want %v", got, want)
	}
	if got := manifest.OwnedPreviousIDs("unlisted"); got != nil {
		t.Fatalf("a system the manifest does not list owns %v", got)
	}
	for _, tc := range []struct {
		system, dir string
		want        bool
	}{
		{"gamma", "gamma", true},
		{"gamma", "beta", true},
		{"gamma", "axon", false}, // another participant's current system: not capturable
		{"gamma", "vendored", false},
		{"axon", "beta", false},
		{"unlisted", "unlisted", true},
		{"unlisted", "beta", false},
	} {
		if got := manifest.OwnsSection(tc.system, tc.dir); got != tc.want {
			t.Errorf("OwnsSection(%q, %q) = %v, want %v", tc.system, tc.dir, got, tc.want)
		}
	}
}

func TestParticipantForAndCanonicalSystem(t *testing.T) {
	t.Parallel()
	manifest := participantsWith(
		renamedParticipant("gamma", fold.MembershipMember, "beta"),
		renamedParticipant("axon", fold.MembershipLeft),
	)
	for _, tc := range []struct {
		id, wantSystem string
		wantStatus     fold.MembershipStatus
		ok             bool
	}{
		{"gamma", "gamma", fold.MembershipMember, true},
		{"beta", "gamma", fold.MembershipMember, true},
		{"axon", "axon", fold.MembershipLeft, true},
		{"nobody", "", fold.MembershipUnknown, false},
	} {
		p, ok := manifest.ParticipantFor(tc.id)
		if ok != tc.ok || p.System != tc.wantSystem || (ok && p.Status != tc.wantStatus) {
			t.Errorf("ParticipantFor(%q) = (%q, %v, %v), want (%q, %v, %v)", tc.id, p.System, p.Status, ok, tc.wantSystem, tc.wantStatus, tc.ok)
		}
	}
	if got := manifest.CanonicalSystem("beta"); got != "gamma" {
		t.Errorf("CanonicalSystem(beta) = %q, want gamma", got)
	}
	if got := manifest.CanonicalSystem("nobody"); got != "nobody" {
		t.Errorf("CanonicalSystem(nobody) = %q, want it unchanged", got)
	}
}

// TestPathSectionOwner: a path maps to the participant whose section, or whose
// previous section, holds it; a left participant is reported as left, not hidden;
// an unknown top-level name and an ambiguous claim map to nobody.
func TestPathSectionOwner(t *testing.T) {
	t.Parallel()
	manifest := participantsWith(
		renamedParticipant("gamma", fold.MembershipMember, "beta"),
		renamedParticipant("axon", fold.MembershipMember),
		renamedParticipant("delta", fold.MembershipLeft, "olddelta"),
	)
	for _, tc := range []struct {
		path       string
		want       PathOwner
		wantClaims bool
	}{
		{"gamma/exchanges/x.md", PathOwner{"gamma", fold.MembershipMember}, true},
		{"beta/provides/feed/contract.md", PathOwner{"gamma", fold.MembershipMember}, true},
		{"beta", PathOwner{"gamma", fold.MembershipMember}, true},
		{"axon/x", PathOwner{"axon", fold.MembershipMember}, true},
		{"delta/x", PathOwner{"delta", fold.MembershipLeft}, true},
		{"olddelta/x", PathOwner{"delta", fold.MembershipLeft}, true},
		{"beta2/x", PathOwner{}, false},
		{"unknown/x", PathOwner{}, false},
		{"decisions/D-1.md", PathOwner{}, false},
		{"space.yaml", PathOwner{}, false},
	} {
		got, ok := manifest.PathSectionOwner(tc.path)
		if ok != tc.wantClaims || got != tc.want {
			t.Errorf("PathSectionOwner(%q) = (%+v, %v), want (%+v, %v)", tc.path, got, ok, tc.want, tc.wantClaims)
		}
	}
	ambiguous := participantsWith(
		renamedParticipant("gamma", fold.MembershipMember, "shared"),
		renamedParticipant("axon", fold.MembershipMember, "shared"),
	)
	// Both list "shared", and neither system holds it, so both claim it.
	if got, ok := ambiguous.PathSectionOwner("shared/x"); ok {
		t.Fatalf("two participants claiming one section mapped it to %+v", got)
	}
}

// TestTheFunnelDerivesTheWritersPreviousIDsFromTheTipManifest: nothing a caller
// passes widens the writer's reach. A renamed writer needs no list to write
// under its old section, a request naming an id the tip manifest does not list
// for it is refused, and a third system gains nothing.
func TestTheFunnelDerivesTheWritersPreviousIDsFromTheTipManifest(t *testing.T) {
	t.Parallel()

	derived, err := prepareWriterPrevious(writerPreviousRequestWithTip(t, "gamma", "beta/provides/feed/contract.md", nil, []string{"beta"}))
	if err != nil {
		t.Fatalf("gamma writing under beta/ with no list of its own: %v", err)
	}
	if got := derived.data.writerPreviousIDs; !slices.Equal(got, []string{"beta"}) {
		t.Fatalf("derived previous ids = %v, want [beta]", got)
	}

	for _, tc := range []struct {
		name     string
		system   string
		path     string
		supplied []string
		tip      []string
	}{
		{"a caller names an id the manifest does not list", "gamma", "alpha/x.md", []string{"alpha"}, []string{"beta"}},
		{"a caller names an id on a tip that lists none", "gamma", "beta/x.md", []string{"beta"}, nil},
		{"a third system names beta", "delta", "beta/x.md", []string{"beta"}, nil},
	} {
		_, err := prepareWriterPrevious(writerPreviousRequestWithTip(t, tc.system, tc.path, tc.supplied, tc.tip))
		if !errors.Is(err, ErrPreparedInvalid) {
			t.Errorf("%s: error = %v, want ErrPreparedInvalid", tc.name, err)
		}
	}

	// The manifest lists beta for gamma only: a third system writing there is
	// refused by the section guard, whatever it passes.
	if _, err := prepareWriterPrevious(writerPreviousRequestWithTip(t, "delta", "beta/x.md", nil, nil)); !errors.Is(err, ErrWrongSection) {
		t.Fatalf("delta writing beta/x.md: error = %v, want ErrWrongSection", err)
	}
	// A write inside the writer's own section stays byte-identical: no read, no ids.
	own, err := prepareWriterPrevious(writerPreviousRequestWithTip(t, "gamma", "gamma/x.md", nil, []string{"beta"}))
	if err != nil {
		t.Fatal(err)
	}
	if len(own.data.writerPreviousIDs) != 0 {
		t.Fatalf("an own-section write froze previous ids %v", own.data.writerPreviousIDs)
	}
}

// TestAHyphenatedPreviousIDStillAddressesTheRenamedParticipant: a system that
// was renamed AWAY from a hyphenated id (`ideas-research` -> `ideasresearch`) is
// still reached by the old id. The previous-id grammar is wider than the id a
// system may carry now, because the rename is the way out of a hyphen.
func TestAHyphenatedPreviousIDStillAddressesTheRenamedParticipant(t *testing.T) {
	t.Parallel()
	manifest := participantsWith(
		renamedParticipant("ideasresearch", fold.MembershipMember, "ideas-research"),
		renamedParticipant("axon", fold.MembershipMember),
	)
	p, ok := manifest.ParticipantFor("ideas-research")
	if !ok || p.System != "ideasresearch" {
		t.Errorf("ParticipantFor(ideas-research) = (%q, %v), want (ideasresearch, true)", p.System, ok)
	}
	if got := manifest.CanonicalSystem("ideas-research"); got != "ideasresearch" {
		t.Errorf("CanonicalSystem(ideas-research) = %q, want ideasresearch", got)
	}
	if got := manifest.OwnedPreviousIDs("ideasresearch"); !slices.Equal(got, []string{"ideas-research"}) {
		t.Errorf("OwnedPreviousIDs(ideasresearch) = %v, want [ideas-research]", got)
	}
	if err := ValidateWriterPreviousIDs("ideasresearch", []string{"ideas-research"}); err != nil {
		t.Errorf("ValidateWriterPreviousIDs refused a hyphenated previous id: %v", err)
	}
}

// TestAHyphenatedPreviousIDKeepsEveryOtherDrop: widening the grammar admits the
// hyphen and nothing else. A reserved top-level name, the participant's own id,
// a repeat, the current system of another participant and a malformed entry are
// still not owned, hyphenated neighbour or not.
func TestAHyphenatedPreviousIDKeepsEveryOtherDrop(t *testing.T) {
	t.Parallel()
	manifest := participantsWith(
		renamedParticipant("gamma", fold.MembershipMember,
			"ideas-research", "ideas-research", "decisions", "vendored", "gamma", "axon", "-bad", "bad-", "a--b", "Not-Ok", "ok-id"),
		renamedParticipant("axon", fold.MembershipMember),
	)
	if got, want := manifest.OwnedPreviousIDs("gamma"), []string{"ideas-research", "ok-id"}; !slices.Equal(got, want) {
		t.Fatalf("OwnedPreviousIDs(gamma) = %v, want %v", got, want)
	}
	// The write-side check has no manifest, so it judges shape, the writer's own
	// id, repeats and reserved names; the other participant's id is the read
	// side's to drop (above).
	for _, refused := range []string{"decisions", "vendored", "gamma", "-bad", "a--b"} {
		if err := ValidateWriterPreviousIDs("gamma", []string{refused}); err == nil {
			t.Errorf("ValidateWriterPreviousIDs accepted %q", refused)
		}
	}
}

// TestAPreviousIDClaimedByTwoParticipantsKeepsTodaysBehaviour pins what a
// manifest that breaks the one-owner rule does, hyphenated id included. The
// manifest policy refuses it (internal/validate); this is the reader's answer
// on a document that got past it: no section owner, and ParticipantFor is
// first-listed-wins. The grammar change must not move either.
func TestAPreviousIDClaimedByTwoParticipantsKeepsTodaysBehaviour(t *testing.T) {
	t.Parallel()
	manifest := participantsWith(
		renamedParticipant("gamma", fold.MembershipMember, "ideas-research"),
		renamedParticipant("axon", fold.MembershipMember, "ideas-research"),
	)
	if got, ok := manifest.PathSectionOwner("ideas-research/x"); ok {
		t.Errorf("a section two participants claim mapped to %+v, want no owner", got)
	}
	p, ok := manifest.ParticipantFor("ideas-research")
	if !ok || p.System != "gamma" {
		t.Errorf("ParticipantFor(ideas-research) = (%q, %v), want the first listed participant, gamma", p.System, ok)
	}
	if got := manifest.CanonicalSystem("ideas-research"); got != "gamma" {
		t.Errorf("CanonicalSystem(ideas-research) = %q, want gamma", got)
	}
}
