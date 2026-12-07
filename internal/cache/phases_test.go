package cache

import (
	"context"
	"testing"
	"time"
)

// recordingPhases is a hand-written PhaseRecorder; a pointer receiver because
// it accumulates.
type recordingPhases struct{ labels []string }

func (r *recordingPhases) Mark(label string) { r.labels = append(r.labels, label) }

func phasesFixtureStore(t *testing.T) *Store {
	t.Helper()
	fx := newFixtureSpace(t, fixtureParticipant{System: "axon"}, fixtureParticipant{System: "seomatrix"})
	base := time.Date(2026, 8, 1, 8, 0, 0, 0, time.UTC)
	showWorkRequestWithAttachments(fx, "XW-axon-20260801-ph01", "axon", base, nil)
	return NewStore("seomatrix", t.TempDir(), []SpaceMirror{{SpaceID: "sp1", Dir: fx.dir, Manifest: mustManifest(t, fx)}}, func() time.Time { return base.Add(time.Hour) }, 0)
}

// A cold read reports the stages of the rebuild, in the order they run, to the
// recorder the context carries. The cache prints nothing; this is how the CLI's
// --timing sees where the time went.
func TestColdInboxReportsItsPhasesInOrder(t *testing.T) {
	t.Parallel()
	store := phasesFixtureStore(t)
	rec := &recordingPhases{}

	if _, err := store.Inbox(WithPhases(context.Background(), rec), false); err != nil {
		t.Fatalf("Inbox: %v", err)
	}

	want := []string{"walk-artifacts", "walk-events", "commit-order", "index-prep", "fold", "overlay", "items", "cursor"}
	pos := 0
	for _, label := range rec.labels {
		if pos < len(want) && label == want[pos] {
			pos++
		}
	}
	if pos != len(want) {
		t.Fatalf("phases = %v, want %v as an ordered subsequence (matched %d of %d)", rec.labels, want, pos, len(want))
	}
}

// A read made without a recorder is the normal case; WithPhases(nil) must not
// install one.
func TestColdInboxWithoutARecorderStillReads(t *testing.T) {
	t.Parallel()
	for name, ctx := range map[string]context.Context{
		"plain context": context.Background(),
		"nil recorder":  WithPhases(context.Background(), nil),
	} {
		store := phasesFixtureStore(t)
		items, err := store.Inbox(ctx, false)
		if err != nil {
			t.Fatalf("%s: Inbox: %v", name, err)
		}
		if len(items) == 0 {
			t.Fatalf("%s: Inbox returned no items", name)
		}
		if got := phasesFrom(ctx); got == nil {
			t.Fatalf("%s: phasesFrom must always return a usable recorder", name)
		}
	}
}
