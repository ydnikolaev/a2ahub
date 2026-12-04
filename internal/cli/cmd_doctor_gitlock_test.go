package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ydnikolaev/a2ahub/internal/host"
	"github.com/ydnikolaev/a2ahub/internal/space"
)

// plantGitLock writes an empty lock file in a throwaway mirror's .git and ages
// its mtime, the way a killed git leaves one (fb-20261120-b546bc).
func plantGitLock(t *testing.T, name string, age time.Duration) (mirror, lock string) {
	t.Helper()
	mirror = t.TempDir()
	lock = filepath.Join(mirror, ".git", name)
	if err := os.MkdirAll(filepath.Dir(lock), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	when := time.Now().Add(-age)
	if err := os.Chtimes(lock, when, when); err != nil {
		t.Fatal(err)
	}
	return mirror, lock
}

// TestDoctorSpaceAccessFlagsAGitLockThatTheFetchNeverTouched is the doctor half
// of fb-20261120-b546bc: a fetch that SUCCEEDS says nothing about the lock
// files a write takes, so a config.lock left by a crashed git left every row
// green while every submit refused for 13 hours. The row must name the file
// and its age, say what clears it, and not offer to restore the space.
func TestDoctorSpaceAccessFlagsAGitLockThatTheFetchNeverTouched(t *testing.T) {
	t.Parallel()
	run := func(t *testing.T, mirror string) (bool, string) {
		t.Helper()
		ref, _ := doctorRealLocalSpace(t, "acme")
		cmd := doctorLocalCommand()
		cmd.resolveCredential = func(context.Context, string, space.CredentialReference) (host.Credential, error) {
			t.Error("a local space's access check resolved a credential")
			return host.Credential{}, errors.New("credential resolved")
		}
		cmd.resolveMirror = func(string, space.Ref, space.MachineConfig) string { return mirror }
		cmd.cloneOrFetch = func(context.Context, string, string, host.Credential) error { return nil }
		return cmd.doctorCheckSpaceAccess(context.Background(), space.ProjectConfig{Spaces: []space.Ref{ref}}, space.MachineConfig{})
	}

	t.Run("an old config.lock fails the row with its path and age", func(t *testing.T) {
		t.Parallel()
		mirror, lock := plantGitLock(t, "config.lock", 13*time.Hour)
		ok, detail := run(t, mirror)
		if ok {
			t.Fatalf("a 13-hour-old config.lock must FAIL the row, got PASS %q", detail)
		}
		for _, want := range []string{lock, "13h0m0s", "delete it", "if no git process is running", "the space is intact, nothing to restore"} {
			if !strings.Contains(detail, want) {
				t.Errorf("detail %q lacks %q", detail, want)
			}
		}
		for _, banned := range []string{"clears by itself", "missing or unreadable", "restore it"} {
			if strings.Contains(detail, banned) {
				t.Errorf("detail %q carries %q", detail, banned)
			}
		}
	})

	t.Run("a young lock is ordinary contention, not a failure", func(t *testing.T) {
		t.Parallel()
		mirror, _ := plantGitLock(t, "config.lock", time.Minute)
		if ok, detail := run(t, mirror); !ok {
			t.Fatalf("a 1-minute-old git lock must not FAIL the row, got %q", detail)
		}
	})

	t.Run("a mirror with no lock passes", func(t *testing.T) {
		t.Parallel()
		if ok, detail := run(t, t.TempDir()); !ok {
			t.Fatalf("a mirror without a lock must pass, got %q", detail)
		}
	})
}

// TestDoctorLockedMirrorDetailShowsAYoungLocksAge: the failed-fetch branch used
// to round a lock's age to the hour, printing "for 0s" for a lock seconds old.
func TestDoctorLockedMirrorDetailShowsAYoungLocksAge(t *testing.T) {
	t.Parallel()
	mirror, lock := plantGitLock(t, "index.lock", 42*time.Second)
	detail := doctorMirrorLockedDetail(space.ErrMirrorLocked, mirror)
	for _, want := range []string{lock, "held for 4", "delete it"} {
		if !strings.Contains(detail, want) {
			t.Errorf("detail %q lacks %q", detail, want)
		}
	}
	if strings.Contains(detail, "held for 0s") {
		t.Errorf("detail %q rounds a young lock's age to zero", detail)
	}
}
