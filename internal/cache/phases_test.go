package cache

import (
	"context"
	"testing"
	"time"

	"github.com/ydnikolaev/a2ahub/internal/host"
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

// The mirror refresh runs in the transport before a read verb does, so the
// Store keeps how long it took for the verb to report. A stale mirror's fetch is
// counted; a fresh mirror, which is never fetched, reads as zero.
func TestLastSyncDurationCountsTheFetchOfAStaleMirror(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		age  time.Duration
		want func(d time.Duration) bool
		desc string
	}{
		{"stale mirror", 2 * time.Hour, func(d time.Duration) bool { return d >= fetchDelay }, ">= the fetch's own duration"},
		{"fresh mirror", 0, func(d time.Duration) bool { return d == 0 }, "0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fx := newFixtureSpace(t, fixtureParticipant{System: "axon"})
			store := NewStore("axon", t.TempDir(), []SpaceMirror{{SpaceID: "sp1", Dir: fx.dir, RepoURL: fx.dir, Manifest: mustManifest(t, fx)}}, time.Now, time.Hour)
			store.SetCloneOrFetchForTest(func(context.Context, string, string, host.Credential) error {
				time.Sleep(fetchDelay) // real elapsed time is the quantity under test
				return nil
			})
			if got := store.LastSyncDuration(); got != 0 {
				t.Fatalf("before any sync, LastSyncDuration = %v, want 0", got)
			}
			if tc.age > 0 {
				ageMirror(t, fx.dir, tc.age)
			}
			if errs := store.SyncIfStale(context.Background()); len(errs) != 0 {
				t.Fatalf("SyncIfStale: %v", errs)
			}
			if got := store.LastSyncDuration(); !tc.want(got) {
				t.Fatalf("LastSyncDuration = %v, want %s", got, tc.desc)
			}
		})
	}
}

const fetchDelay = 30 * time.Millisecond

// PhasesFrom hands a composer of reads over this store (the dashboard assemble)
// the recorder the context carries, so its stages land beside the rebuild's own
// on one clock; with none it hands back a recorder that is safe to call.
func TestPhasesFromReturnsTheContextRecorderOrANoOp(t *testing.T) {
	t.Parallel()
	rec := &recordingPhases{}
	PhasesFrom(WithPhases(context.Background(), rec)).Mark("stage")
	if len(rec.labels) != 1 || rec.labels[0] != "stage" {
		t.Fatalf("a mark through PhasesFrom did not reach the context's recorder: %v", rec.labels)
	}
	PhasesFrom(context.Background()).Mark("ignored") // must not panic
}
