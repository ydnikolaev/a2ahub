package html

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ydnikolaev/a2ahub/internal/cache"
	"github.com/ydnikolaev/a2ahub/internal/space"
	"github.com/ydnikolaev/a2ahub/testkit/devkitspace"
)

// stageRecorder is the recorder `a2a html --timing` hands in, reduced to the
// gap-since-last-mark arithmetic the real clock uses.
type stageRecorder struct {
	mu    sync.Mutex
	last  time.Time
	spent map[string]time.Duration
}

func newStageRecorder() *stageRecorder {
	return &stageRecorder{last: time.Now(), spent: map[string]time.Duration{}}
}

func (r *stageRecorder) Mark(label string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	r.spent[label] += now.Sub(r.last)
	r.last = now
}

// devkitStore connects a Store to a generated space the way `a2a` does: the
// mirror is the clone, the manifest is the clone's space.yaml, the cache lives
// under the project.
func devkitStore(tb testing.TB, opts devkitspace.Options) (newStore func() *cache.Store, own string) {
	tb.Helper()
	root := tb.TempDir()
	generated := devkitspace.Build(tb, root, opts)
	project, _ := devkitspace.Connect(tb, root, generated)
	mirrorDir := filepath.Join(project, ".a2a", "cache", "mirrors", generated.ID)
	raw, err := os.ReadFile(filepath.Join(mirrorDir, "space.yaml"))
	if err != nil {
		tb.Fatalf("read manifest: %v", err)
	}
	manifest, err := space.ParseManifest(raw)
	if err != nil {
		tb.Fatalf("parse manifest: %v", err)
	}
	cacheDir := filepath.Join(project, ".a2a", "cache")
	mirrors := []cache.SpaceMirror{{SpaceID: generated.ID, Dir: mirrorDir, RepoURL: generated.OriginDir, Manifest: manifest}}
	return func() *cache.Store {
		return cache.NewStore(generated.OwnSystem, cacheDir, mirrors, time.Now, 0)
	}, generated.OwnSystem
}

// The stages `a2a html --timing` prints beneath "assemble" exist because the
// recorder in the context reaches Assemble; with none in the context the marks
// are no-ops and the model is the same.
func TestAssemble_MarksItsStagesOnTheContextRecorder(t *testing.T) {
	t.Parallel()
	newStore, _ := devkitStore(t, devkitspace.Options{Participants: 4, Documents: 40, Commits: 90, Seed: 7})
	rec := newStageRecorder()
	withRecorder, err := Assemble(cache.WithPhases(context.Background(), rec), newStore(), "", time.Now())
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	for _, stage := range []string{"nodes", "contract-deps", "dashboard-snapshot", "map-items", "aggregates", "threads", "thread-admit", "exchange-edges", "protocol-flags", "flags", "show-many", "details", "documents", "release-notes"} {
		if _, ok := rec.spent[stage]; !ok {
			t.Errorf("Assemble never marked stage %q; marked %v", stage, rec.spent)
		}
	}
	bare, err := Assemble(context.Background(), newStore(), "", time.Now())
	if err != nil {
		t.Fatalf("Assemble without a recorder: %v", err)
	}
	if len(withRecorder.Threads) != len(bare.Threads) || len(withRecorder.ArtifactDetails) != len(bare.ArtifactDetails) {
		t.Errorf("a recorder changed the model: threads %d vs %d, details %d vs %d",
			len(withRecorder.Threads), len(bare.Threads), len(withRecorder.ArtifactDetails), len(bare.ArtifactDetails))
	}
}

// BenchmarkAssembleDevkitScale is the in-process measurement of assemble on a
// generated space shaped like the live devkit space (federation-2026-12 P4a):
// the stage rows `a2a html --timing` prints are reported as `<stage>-ms`
// metrics, and a CPU profile of the loop names the functions under them.
//
//	go test ./internal/html -run '^$' -bench AssembleDevkitScale -benchtime 5x -cpuprofile cpu.out
//
// Each iteration is a new Store over the same cache directory, as a new
// process would be: the first iteration rebuilds the projection, the rest read
// it. The history validator is nil, so contract version details short-circuit
// to "unavailable" (the generated space publishes no contracts either way).
func BenchmarkAssembleDevkitScale(b *testing.B) {
	newStore, own := devkitStore(b, devkitspace.DevkitScale())
	for _, self := range []string{"", "sketchdom"} {
		name := "own-" + own
		if self != "" {
			name = "system-" + self
		}
		b.Run(name, func(b *testing.B) {
			totals := map[string]time.Duration{}
			for b.Loop() {
				rec := newStageRecorder()
				ctx := cache.WithPhases(context.Background(), rec)
				if _, err := Assemble(ctx, newStore(), self, time.Now()); err != nil {
					b.Fatalf("Assemble: %v", err)
				}
				for stage, spent := range rec.spent {
					totals[stage] += spent
				}
			}
			for stage, spent := range totals {
				b.ReportMetric(float64(spent.Microseconds())/1000/float64(b.N), stage+"-ms")
			}
		})
	}
}
