// size: medium: state and lock files on a real disk, the thing under test
package statefile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestReadAndWrite: what Write stores Read returns, a missing file stays
// os.ErrNotExist for the callers that start from it, and a bad or oversized
// file is refused.
func TestReadAndWrite(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "nested", "state.json")
	var got map[string]int
	if err := Read(path, &got); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Read(missing) = %v, want os.ErrNotExist", err)
	}
	if err := Write(path, map[string]int{"a": 1}); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if err := Read(path, &got); err != nil || got["a"] != 1 {
		t.Fatalf("Read = %v, %v, want a=1", got, err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("Stat = %v, %v, want mode 0600", info, err)
	}
	for name, raw := range map[string][]byte{"junk": []byte("{"), "oversized": make([]byte, maxStateBytes+1)} {
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatalf("seed %s: %v", name, err)
		}
		if err := Read(path, &got); err == nil {
			t.Fatalf("Read(%s) = nil, want a refusal", name)
		}
	}
}

// TestFileLockReleaseDoesNotReapATakenOverLock is computed-not-listed-2026-08
// P6 AC-4 (US-3): a holder slower than staleLockAge must not have its lock
// reaped by a contender and then, on its own late release, delete the
// contender's now-live lock out from under it.
//
// Before this phase, WithLock's fifth advisory lock removed
// unconditionally (`defer func() { _ = os.Remove(lock) }()`), unlike the
// other four locks in this repo (internal/space/mirrorlock.go's compare-
// before-delete Release, internal/space/worklease_store.go's four-way
// os.SameFile check). This test drives exactly the race
// internal/space/mirrorlock.go's own doc comment names: a slow holder A
// stays past staleLockAge, a contender B takes the lock over as stale, and
// then A's own release finally runs. B's lock must survive.
func TestFileLockReleaseDoesNotReapATakenOverLock(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	lockPath := filepath.Join(dir, "state.json.lock")

	// Holder A acquires the lock.
	tokenA, err := createFileLock(lockPath)
	if err != nil {
		t.Fatalf("createFileLock (A): %v", err)
	}

	// A is slow: back-date the lock file's mtime past staleLockAge, exactly
	// what WithLock's own staleness check reads (os.Stat + ModTime).
	stale := time.Now().Add(-(staleLockAge + time.Second))
	if err := os.Chtimes(lockPath, stale, stale); err != nil {
		t.Fatalf("os.Chtimes: %v", err)
	}

	// Contender B observes the lock is stale and takes it over — the exact
	// steps WithLock's own loop performs (remove, then re-race via
	// O_EXCL).
	if err := os.Remove(lockPath); err != nil {
		t.Fatalf("remove stale lock: %v", err)
	}
	tokenB, err := createFileLock(lockPath)
	if err != nil {
		t.Fatalf("createFileLock (B): %v", err)
	}
	if tokenA == tokenB {
		t.Fatalf("A and B minted the same token: %q", tokenA)
	}

	// A finally releases, late. It must NOT delete B's live lock.
	if err := releaseFileLock(lockPath, tokenA); err != nil {
		t.Fatalf("releaseFileLock (A, late): %v", err)
	}
	raw, err := os.ReadFile(lockPath)
	if err != nil {
		t.Fatalf("B's lock did not survive A's late release: %v", err)
	}
	if string(raw) != tokenB {
		t.Fatalf("lock content = %q, want B's token %q — A's release touched a lock it no longer owned", raw, tokenB)
	}

	// B releases normally; now the lock is actually gone.
	if err := releaseFileLock(lockPath, tokenB); err != nil {
		t.Fatalf("releaseFileLock (B): %v", err)
	}
	if _, err := os.Stat(lockPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected the lock removed after B's own release, stat err = %v", err)
	}
	// WithLock's deferred release must tolerate an already-gone lock.
	if err := releaseFileLock(lockPath, tokenB); err != nil {
		t.Fatalf("releaseFileLock (second, already gone): %v", err)
	}
}

// TestWithLockSurvivesATakeoverAcrossAHold is the end-to-end shape of
// the same fix, driven through WithLock itself rather than the two
// unexported helpers directly: a slow holder's deferred release must not
// destroy a contender's lock that took over while it was still running fn().
// The slow holder starts on a crashed owner's stale lock, which it must reap.
func TestWithLockSurvivesATakeoverAcrossAHold(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	lockPath := statePath + ".lock"

	if err := os.WriteFile(lockPath, nil, 0o600); err != nil {
		t.Fatalf("seed lock: %v", err)
	}
	crashed := time.Now().Add(-(staleLockAge + time.Second))
	if err := os.Chtimes(lockPath, crashed, crashed); err != nil {
		t.Fatalf("age lock: %v", err)
	}

	slowHolderBackdated := make(chan struct{})
	slowHolderDone := make(chan struct{})
	slowErr := make(chan error, 1)
	go func() {
		slowErr <- WithLock(t.Context(), statePath, func() error {
			// Simulate a hold that outlives staleLockAge: back-date the
			// lock's own mtime so a contender observes it as stale while
			// this holder is still "working".
			stale := time.Now().Add(-(staleLockAge + time.Second))
			err := os.Chtimes(lockPath, stale, stale)
			close(slowHolderBackdated)
			if err != nil {
				return fmt.Errorf("back-date the lock: %w", err)
			}
			<-slowHolderDone
			return nil
		})
	}()

	select {
	case <-slowHolderBackdated:
	case err := <-slowErr:
		t.Fatalf("slow holder never took the lock: %v", err)
	}

	// The contender takes the lock over and finishes quickly, BEFORE the
	// slow holder's own deferred release runs.
	contenderDone := make(chan error, 1)
	go func() {
		contenderDone <- WithLock(t.Context(), statePath, func() error { return nil })
	}()
	if err := <-contenderDone; err != nil {
		t.Fatalf("contender WithLock: %v", err)
	}

	// Only now let the slow holder finish and release.
	close(slowHolderDone)
	if err := <-slowErr; err != nil {
		t.Fatalf("slow holder WithLock: %v", err)
	}

	// The lock must be gone (the contender released it), never left behind
	// by the slow holder deleting something it no longer owned and the
	// contender's own release then finding nothing.
	if _, err := os.Stat(lockPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no lock file left behind, stat err = %v", err)
	}
}
