package space

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ydnikolaev/a2ahub/internal/host"
	"github.com/ydnikolaev/a2ahub/testkit/spacefixture"
)

// TestLeftoverGitLockRefusalLeadsWithPathAndAge is fb-20261120-b546bc: a
// zero-byte config.lock left by a killed git refused every submit for 13 hours
// behind "locked by a concurrent git process; re-run". The refusal must lead
// with the file and its age and say to delete it when nothing runs, while
// errors.Is(ErrMirrorLocked) still holds for every caller that branches on it.
func TestLeftoverGitLockRefusalLeadsWithPathAndAge(t *testing.T) {
	t.Parallel()

	fx := spacefixture.New(t, "axon")
	dest := filepath.Join(t.TempDir(), "mirror")
	if err := CloneOrFetch(context.Background(), dest, fx.RemoteURL(), host.Credential{}); err != nil {
		t.Fatalf("seed clone: %v", err)
	}
	lockPath := filepath.Join(dest, ".git", "config.lock")
	if err := os.WriteFile(lockPath, nil, 0o644); err != nil {
		t.Fatalf("plant config.lock: %v", err)
	}
	old := time.Now().Add(-13 * time.Hour)
	if err := os.Chtimes(lockPath, old, old); err != nil {
		t.Fatal(err)
	}

	lock, err := AcquireMirrorLock(context.Background(), dest)
	if err != nil {
		t.Fatalf("AcquireMirrorLock: %v", err)
	}
	defer func() { _ = lock.Release() }()

	err = checkoutRemoteHeadWithin(context.Background(), lock, dest, 80*time.Millisecond)
	if !errors.Is(err, ErrMirrorLocked) {
		t.Fatalf("error = %v, want errors.Is ErrMirrorLocked", err)
	}
	msg := err.Error()
	if !strings.HasPrefix(msg, "git lock file still present") {
		t.Errorf("refusal %q must lead with the lock file, not the sentinel", msg)
	}
	for _, want := range []string{lockPath, "held for 13h0m0s", "delete it", "left by a crashed git"} {
		if !strings.Contains(msg, want) {
			t.Errorf("refusal %q lacks %q", msg, want)
		}
	}
	if strings.Contains(msg, "concurrent git process") {
		t.Errorf("refusal %q still blames a concurrent process", msg)
	}
}

func TestStaleGitLocksHonoursTheThreshold(t *testing.T) {
	t.Parallel()
	now := time.Now()
	dir := t.TempDir()
	gitDir := filepath.Join(dir, ".git")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	plant := func(name string, age time.Duration) string {
		p := filepath.Join(gitDir, name)
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		when := now.Add(-age)
		if err := os.Chtimes(p, when, when); err != nil {
			t.Fatal(err)
		}
		return p
	}
	young := plant("index.lock", GitLockStaleAfter-time.Minute)
	old := plant("config.lock", GitLockStaleAfter+time.Minute)

	got := StaleGitLocks(dir, now)
	if len(got) != 1 || got[0] != old {
		t.Fatalf("StaleGitLocks = %v, want only %s (young %s must not count)", got, old, young)
	}
}

func TestDescribeGitLocksNeverRoundsAYoungLockToZero(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	p := filepath.Join(dir, "x.lock")
	if err := os.WriteFile(p, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	when := time.Now().Add(-42 * time.Second)
	if err := os.Chtimes(p, when, when); err != nil {
		t.Fatal(err)
	}
	got := DescribeGitLocks([]string{p, filepath.Join(dir, "gone.lock")}, time.Now())
	if !strings.Contains(got, "held for 42s") && !strings.Contains(got, "held for 43s") {
		t.Errorf("DescribeGitLocks = %q, want the 42s age", got)
	}
	if !strings.Contains(got, "gone.lock (age unknown)") {
		t.Errorf("DescribeGitLocks = %q, want an unreadable lock to read age unknown", got)
	}
}
