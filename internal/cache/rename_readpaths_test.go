package cache

import (
	"context"
	"testing"
	"time"
)

// renamedSpace builds a space where gamma holds the id beta carried before a
// rename (space.yaml `previous_ids: [beta]`), and axon addressed an open work
// request to the OLD id.
func renamedSpace(t *testing.T) (*fixtureSpace, string) {
	t.Helper()
	fx := newFixtureSpace(t,
		fixtureParticipant{System: "axon"},
		fixtureParticipant{System: "gamma", PreviousIDs: []string{"beta"}},
		fixtureParticipant{System: "seomatrix"},
	)
	const id = "XW-axon-20260801-rnm1"
	base := time.Date(2026, 8, 1, 9, 0, 0, 0, time.UTC)
	fields := wr(id, "addressed to the old id", "axon", []string{"beta"}, "p2", false)
	fields["thread"] = "thread:axon-20260801-rnm1"
	fx.commitArtifact("axon/exchanges/"+id+".md", fields, "body")
	fx.commitEvent("axon", fxULID(1), evt(id, "submit", "axon", base))
	return fx, id
}

// TestWait_RenamedSystemWakesOnAnEventOnAnArtifactAddressedToItsOldID: wait
// compares `to` with the own system, so the read model it judges against has to
// name the participant that holds the id now — otherwise a renamed system never
// wakes for what was addressed to its previous id.
func TestWait_RenamedSystemWakesOnAnEventOnAnArtifactAddressedToItsOldID(t *testing.T) {
	t.Parallel()
	fx, id := renamedSpace(t)
	base := time.Date(2026, 8, 1, 9, 0, 0, 0, time.UTC)
	store := NewStore("gamma", t.TempDir(), []SpaceMirror{{SpaceID: "sp1", Dir: fx.dir, Manifest: mustManifest(t, fx)}},
		func() time.Time { return base.Add(24 * time.Hour) }, 0)
	w := NewWaiter(store)
	wt := &spaceWatch{sm: store.spaceMirrorsSnapshot()[0], idx: 0}
	cand := waitCandidate{Space: "sp1", ULID: fxULID(2), ActorSystem: "seomatrix", Transition: "note", Subject: id, At: fxAt(base.Add(time.Hour))}

	got, err := w.selectWithIndex(context.Background(), wt, []waitCandidate{cand},
		judgement{})
	if err != nil {
		t.Fatalf("selectWithIndex: %v", err)
	}
	if len(got.Events) != 1 || got.Events[0].Why != WhyAddressed || got.Events[0].Subject != id {
		t.Fatalf("events = %+v, want exactly the note, why=%q (the artifact is addressed to beta, gamma's previous id)", got.Events, WhyAddressed)
	}
}

// TestBuildNotifyIndex_ReportsTheCanonicalIDsOfARenamedParticipant: the notifier
// reads the same projection as every verb, so `to` names the participant that
// holds the id now.
func TestBuildNotifyIndex_ReportsTheCanonicalIDsOfARenamedParticipant(t *testing.T) {
	t.Parallel()
	fx, id := renamedSpace(t)

	idx, _, err := BuildNotifyIndex(context.Background(), "sp1", fx.dir, mustManifest(t, fx), time.Now())
	if err != nil {
		t.Fatalf("BuildNotifyIndex: %v", err)
	}
	fa := findNotifyArtifact(t, idx, id)
	if len(fa.To) != 1 || fa.To[0] != "gamma" {
		t.Fatalf("To = %v, want [gamma] (beta is gamma's previous id)", fa.To)
	}
	if !containsString(fa.Addressees, "gamma") || containsString(fa.Addressees, "beta") {
		t.Fatalf("Addressees = %v, want gamma and never beta", fa.Addressees)
	}
}

// TestOperationalEvidence_ReportsTheCanonicalIDsOfARenamedParticipant: a thread's
// participants are the systems that hold the ids now.
func TestOperationalEvidence_ReportsTheCanonicalIDsOfARenamedParticipant(t *testing.T) {
	t.Parallel()
	fx, _ := renamedSpace(t)
	store := newThreadStore(t, fx, "sp1")

	evidence, err := store.OperationalEvidence(context.Background())
	if err != nil {
		t.Fatalf("OperationalEvidence: %v", err)
	}
	var found *OperationalThread
	for i := range evidence.Threads {
		if evidence.Threads[i].Thread == "thread:axon-20260801-rnm1" {
			found = &evidence.Threads[i]
		}
	}
	if found == nil {
		t.Fatalf("thread not in evidence: %+v", evidence.Threads)
	}
	if !containsString(found.Participants, "gamma") || containsString(found.Participants, "beta") {
		t.Fatalf("Participants = %v, want gamma and never beta", found.Participants)
	}
	if containsString(found.WaitingOn, "beta") {
		t.Fatalf("WaitingOn = %v names the previous id", found.WaitingOn)
	}
}
