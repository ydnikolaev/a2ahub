package cache

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ydnikolaev/a2ahub/internal/host"
)

func TestClaimStatuslineRefreshLease_ConcurrentSingleWinner(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	now := time.Date(2026, 7, 30, 12, 0, 0, 0, time.UTC)
	store := NewStore("axon", dir, []SpaceMirror{{SpaceID: "sp1", Dir: t.TempDir()}}, func() time.Time { return now }, time.Hour)

	const contenders = 16
	var winners atomic.Int32
	var wg sync.WaitGroup
	wg.Add(contenders)
	for range contenders {
		go func() {
			defer wg.Done()
			if store.ClaimStatuslineRefreshLease() {
				winners.Add(1)
			}
		}()
	}
	wg.Wait()

	if got := winners.Load(); got != 1 {
		t.Fatalf("lease winners = %d, want exactly 1", got)
	}
}

func TestClaimStatuslineRefreshLease_FreshAndUpdateCases(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 7, 30, 12, 0, 0, 0, time.UTC)

	t.Run("fresh mirror does not claim", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		head := filepath.Join(dir, ".git", "HEAD")
		if err := os.MkdirAll(filepath.Dir(head), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(head, []byte("ref: refs/heads/main\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(head, now, now); err != nil {
			t.Fatal(err)
		}
		store := NewStore("axon", t.TempDir(), []SpaceMirror{{SpaceID: "sp1", Dir: dir}}, func() time.Time { return now }, time.Hour)
		if store.ClaimStatuslineRefreshLease() {
			t.Fatal("fresh mirror claimed a refresh lease")
		}
	})

	t.Run("stale update checker claims without spaces", func(t *testing.T) {
		t.Parallel()
		cachePath := seedUpdateCache(t, t.TempDir(), "0.1.0", now.Add(-2*time.Hour))
		store := NewStore("axon", t.TempDir(), nil, func() time.Time { return now }, time.Hour)
		store.EnableUpdateNotice("0.1.0", cachePath, time.Hour, func(_ context.Context) {})
		if !store.ClaimStatuslineRefreshLease() {
			t.Fatal("stale enabled update cache did not claim a refresh lease")
		}
	})
}

func TestClaimStatuslineRefreshLease_ExpiredAndRelease(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	now := time.Date(2026, 7, 30, 12, 0, 0, 0, time.UTC)
	store := NewStore("axon", dir, []SpaceMirror{{SpaceID: "sp1", Dir: t.TempDir()}}, func() time.Time { return now }, time.Hour)

	if !store.ClaimStatuslineRefreshLease() {
		t.Fatal("first claim failed")
	}
	if store.ClaimStatuslineRefreshLease() {
		t.Fatal("live lease allowed a second claim")
	}

	ReleaseStatuslineRefreshLease(dir)
	if !store.ClaimStatuslineRefreshLease() {
		t.Fatal("explicit release did not allow a new claim")
	}

	later := now.Add(statuslineRefreshLeaseTTL + time.Second)
	expired := NewStore("axon", dir, []SpaceMirror{{SpaceID: "sp1", Dir: t.TempDir()}}, func() time.Time { return later }, time.Hour)
	if !expired.ClaimStatuslineRefreshLease() {
		t.Fatal("expired lease did not allow recovery")
	}
}

func TestClaimStatuslineRefreshLease_ConcurrentExpiredSingleWinner(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	claimedAt := time.Date(2026, 7, 30, 12, 0, 0, 0, time.UTC)
	staleStore := NewStore("axon", dir, []SpaceMirror{{SpaceID: "sp1", Dir: t.TempDir()}}, func() time.Time { return claimedAt }, time.Hour)
	if !staleStore.ClaimStatuslineRefreshLease() {
		t.Fatal("seed stale claim failed")
	}

	now := claimedAt.Add(statuslineRefreshLeaseTTL + time.Second)
	store := NewStore("axon", dir, []SpaceMirror{{SpaceID: "sp1", Dir: t.TempDir()}}, func() time.Time { return now }, time.Hour)
	const contenders = 16
	var winners atomic.Int32
	var wg sync.WaitGroup
	wg.Add(contenders)
	for range contenders {
		go func() {
			defer wg.Done()
			if store.ClaimStatuslineRefreshLease() {
				winners.Add(1)
			}
		}()
	}
	wg.Wait()

	if got := winners.Load(); got != 1 {
		t.Fatalf("expired lease winners = %d, want exactly 1", got)
	}
}

// TestStore_ReadCredentialIsResolvedLazily pins the read side's credential
// contract: the resolver (cmd/a2a's, which can exec `gh auth token`) runs only
// when a fetch actually happens, a fetch receives what it resolved, a space is
// resolved once however often it is fetched, and a credential carried
// statically on the SpaceMirror wins without asking.
func TestStore_ReadCredentialIsResolvedLazily(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	// One fixture per subtest: they age their mirror's sync markers.
	newMirror := func(t *testing.T) (*fixtureSpace, SpaceMirror) {
		fx := newFixtureSpace(t, fixtureParticipant{System: "axon"})
		return fx, SpaceMirror{SpaceID: "sp1", Dir: fx.dir, RepoURL: fx.dir, Manifest: mustManifest(t, fx)}
	}

	t.Run("non-fetching reads never resolve, a fetch gets the token once", func(t *testing.T) {
		t.Parallel()
		fx, mirror := newMirror(t)
		store := NewStore("axon", t.TempDir(), []SpaceMirror{mirror}, time.Now, time.Hour)
		var resolved atomic.Int32
		store.SetCredentialResolver(func(_ context.Context, spaceID string) host.Credential {
			resolved.Add(1)
			return host.Credential{Token: "token-for-" + spaceID}
		})
		var fetched []string
		store.SetCloneOrFetchForTest(func(_ context.Context, _, _ string, c host.Credential) error {
			fetched = append(fetched, c.Token)
			return nil
		})

		if _, err := store.Inbox(ctx, false); err != nil {
			t.Fatalf("Inbox: %v", err)
		}
		if _, err := store.Outbox(ctx, false); err != nil {
			t.Fatalf("Outbox: %v", err)
		}
		if _, err := store.AllSkippedFiles(ctx); err != nil {
			t.Fatalf("AllSkippedFiles: %v", err)
		}
		if errs := store.SyncIfStale(ctx); len(errs) != 0 { // fresh mirror: no fetch
			t.Fatalf("SyncIfStale (fresh): %v", errs)
		}
		if got := resolved.Load(); got != 0 {
			t.Fatalf("resolver ran %d times for reads that never fetch, want 0", got)
		}

		for range 2 {
			ageMirror(t, fx.dir, time.Hour)
			if errs := store.SyncIfStale(ctx); len(errs) != 0 {
				t.Fatalf("SyncIfStale (stale): %v", errs)
			}
		}
		if len(fetched) != 2 || fetched[0] != "token-for-sp1" || fetched[1] != "token-for-sp1" {
			t.Fatalf("fetch credentials = %q, want two fetches that each received %q", fetched, "token-for-sp1")
		}
		if got := resolved.Load(); got != 1 {
			t.Fatalf("resolver ran %d times across two fetches of one space, want 1", got)
		}
	})

	t.Run("a static credential wins and is not resolved over", func(t *testing.T) {
		t.Parallel()
		fx, mirror := newMirror(t)
		static := mirror
		static.Credential = host.Credential{Token: "static-token"}
		store := NewStore("axon", t.TempDir(), []SpaceMirror{static}, time.Now, time.Hour)
		var resolved atomic.Int32
		store.SetCredentialResolver(func(context.Context, string) host.Credential {
			resolved.Add(1)
			return host.Credential{Token: "resolved-token"}
		})
		var got string
		store.SetCloneOrFetchForTest(func(_ context.Context, _, _ string, c host.Credential) error {
			got = c.Token
			return nil
		})
		ageMirror(t, fx.dir, time.Hour)
		if errs := store.SyncIfStale(ctx); len(errs) != 0 {
			t.Fatalf("SyncIfStale: %v", errs)
		}
		if got != "static-token" || resolved.Load() != 0 {
			t.Fatalf("fetch got %q (resolver ran %d times), want the static token and no resolution", got, resolved.Load())
		}
	})
}
