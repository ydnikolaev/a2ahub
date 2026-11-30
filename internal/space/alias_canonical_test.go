package space

import (
	"slices"
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/fold"
)

func renamedManifest() Manifest {
	return participantsWith(
		renamedParticipant("gamma", fold.MembershipMember, "beta"),
		renamedParticipant("axon", fold.MembershipMember),
		renamedParticipant("omega", fold.MembershipLeft, "oldomega"),
	)
}

// TestResolveSystemAndMembershipViewAnswerForAPreviousIDLikeTheCurrentOne: an
// address by an old id gets exactly the verdict an address by the new id does,
// and the left/unknown distinction is preserved.
func TestResolveSystemAndMembershipViewAnswerForAPreviousIDLikeTheCurrentOne(t *testing.T) {
	t.Parallel()
	m := renamedManifest()
	for _, tc := range []struct {
		id           string
		member, left bool
		status       fold.MembershipStatus
	}{
		{"gamma", true, false, fold.MembershipMember},
		{"beta", true, false, fold.MembershipMember},
		{"omega", true, true, fold.MembershipLeft},
		{"oldomega", true, true, fold.MembershipLeft},
		{"nobody", false, false, fold.MembershipUnknown},
	} {
		member, left := m.ResolveSystem(tc.id)
		if member != tc.member || left != tc.left {
			t.Errorf("ResolveSystem(%q) = (%v, %v), want (%v, %v)", tc.id, member, left, tc.member, tc.left)
		}
		if got := m.MembershipView(tc.id); got != tc.status {
			t.Errorf("MembershipView(%q) = %v, want %v", tc.id, got, tc.status)
		}
	}
}

// TestCanonicalEnvelopeAndEventsMapOldIDsToTheirParticipantWithoutMutating: from,
// to and the required approvers move to the current id; the caller's slices are
// untouched; an id nobody holds passes through; nil stays nil.
func TestCanonicalEnvelopeAndEventsMapOldIDsToTheirParticipantWithoutMutating(t *testing.T) {
	t.Parallel()
	m := renamedManifest()
	to := []string{"beta", "axon", "stranger"}
	approvers := []string{"beta"}
	env := fold.Envelope{ID: "XQ-beta-20260101-aaaa", From: "beta", To: to, RequiredApprovers: approvers}
	got := m.CanonicalEnvelope(env)
	if got.From != "gamma" || !slices.Equal(got.To, []string{"gamma", "axon", "stranger"}) || !slices.Equal(got.RequiredApprovers, []string{"gamma"}) {
		t.Fatalf("CanonicalEnvelope = %+v", got)
	}
	if !slices.Equal(to, []string{"beta", "axon", "stranger"}) || !slices.Equal(approvers, []string{"beta"}) {
		t.Fatalf("the caller's slices were mutated: to=%v approvers=%v", to, approvers)
	}
	if bare := m.CanonicalEnvelope(fold.Envelope{From: "beta"}); bare.To != nil || bare.RequiredApprovers != nil {
		t.Fatalf("nil must stay nil, got to=%v approvers=%v", bare.To, bare.RequiredApprovers)
	}

	evs := []fold.Event{{ULID: "1", Actor: fold.Actor{System: "beta"}}, {ULID: "2", Actor: fold.Actor{System: "axon"}}}
	canon := m.CanonicalEvents(evs)
	if canon[0].Actor.System != "gamma" || canon[1].Actor.System != "axon" || evs[0].Actor.System != "beta" {
		t.Fatalf("CanonicalEvents = %+v (input %+v)", canon, evs)
	}
}

func TestArtifactSectionKeepsAPreRenameArtifactBesideItsSiblings(t *testing.T) {
	t.Parallel()
	m := renamedManifest()
	for _, tc := range []struct{ writer, idSystem, want string }{
		{"gamma", "beta", "beta"},   // a new version of an artifact minted as beta stays under beta/
		{"gamma", "gamma", "gamma"}, // an id minted under the current id lands in the current section
		{"gamma", "axon", "gamma"},  // another participant's id is never a section gamma owns
		{"axon", "beta", "axon"},    // nor can a third member borrow gamma's previous section
	} {
		if got := m.ArtifactSection(tc.writer, tc.idSystem); got != tc.want {
			t.Errorf("ArtifactSection(%q, %q) = %q, want %q", tc.writer, tc.idSystem, got, tc.want)
		}
	}
}

func TestHasPreviousSystemIDsIsTrueOnlyWhenAnIDCanBeMapped(t *testing.T) {
	t.Parallel()
	if !renamedManifest().HasPreviousSystemIDs() {
		t.Fatal("a manifest with a previous id must report it")
	}
	if participantsWith(renamedParticipant("axon", fold.MembershipMember)).HasPreviousSystemIDs() {
		t.Fatal("a manifest that never renamed anything must report none")
	}
}
