//go:build darwin || linux

package space

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ydnikolaev/a2ahub/internal/host"
	"github.com/ydnikolaev/a2ahub/testkit/spacefixture"
)

// waitForFile polls until path exists or the bound passes. It is the
// observable-state wait the testing rails ask for: the shim announces that it
// has installed its signal handling by creating the file, and signalling it
// any earlier would test the shell's default disposition instead.
func waitForFile(t *testing.T, path string, bound time.Duration) {
	t.Helper()
	deadline := time.Now().Add(bound)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s did not appear within %s", path, bound)
		}
		time.Sleep(5 * time.Millisecond) // reason: polling an observable file between checks, not a sync-by-sleep
	}
}

// installGitShim writes script as `git` first on PATH and returns the shim's
// directory. The caller must not be parallel: PATH is process-wide.
func installGitShim(t *testing.T, script string) string {
	t.Helper()
	shimDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(shimDir, "git"), []byte(script), 0o755); err != nil {
		t.Fatalf("write git shim: %v", err)
	}
	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return shimDir
}

// A failed clone or fetch puts git's argv and stderr into the error, which
// reaches terminals, transcripts and logs. Neither may carry the credential.
// The shim fails every call and echoes its argv to stderr, as git's own tracing
// would.
func TestAFailedCloneOrFetchNeverPrintsTheCredential(t *testing.T) {
	// reason: t.Setenv (PATH) cannot run in a parallel test.
	shimDir := installGitShim(t, "#!/bin/sh\nfor a in \"$@\"; do printf '%s\\n' \"$a\"; done >&2\nexit 128\n")
	encoded := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + gitShimToken))
	// An operator's config can also hold a token in the URL itself.
	const urlToken = "TEST-FAKE-URL-TOKEN-DO-NOT-SHIP"
	repoURL := "https://user:" + urlToken + "@example.invalid/o/r"

	for _, verb := range []string{"clone", "fetch"} {
		dest := filepath.Join(shimDir, verb)
		if verb == "fetch" {
			if err := os.MkdirAll(filepath.Join(dest, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		err := CloneOrFetch(context.Background(), dest, repoURL, host.Credential{Token: gitShimToken})
		if err == nil {
			t.Fatalf("%s: CloneOrFetch succeeded against a failing git", verb)
		}
		for _, secret := range []string{gitShimToken, encoded, urlToken} {
			if strings.Contains(err.Error(), secret) {
				t.Errorf("%s: the error carries the credential:\n%s", verb, err)
			}
		}
		if !strings.Contains(err.Error(), verb) {
			t.Errorf("%s: the error does not name the subcommand:\n%s", verb, err)
		}
	}
}

// TestRunGitOutputStopsGitWithSIGTERM is fb-20261204-1f37b6's root cause: a
// git whose context ended was SIGKILLed, which git cannot clean up after, so a
// checkout killed mid-write left .git/index.lock and every later write to the
// mirror refused. The stop must be a signal git handles (SIGTERM), and a git
// that honours it must exit by its own status, not be SIGKILLed after the
// grace. The claim is read from how git ended (its own exit 143, not a
// signal), never from a wall-clock bound against the grace: on a loaded host
// the shim's stop can lag, and a timing assertion would then fail a correct
// stop path (post-merge run at 80ad08e1: 2.001s, the grace to the nanosecond).
//
// The shim holds no background child. A `sleep 30 &` inherits the stdout pipe,
// and its stop was a race: the shell's trap kills "$child" while that child
// may still be between fork and exec, where it has the shell's trap
// disposition and swallows the TERM, so it outlived the shell and held the
// pipe until WaitDelay closed it, exactly one grace later. A foreground
// short sleep per tick cannot outlive the shell by more than one tick.
func TestRunGitOutputStopsGitWithSIGTERM(t *testing.T) {
	// reason: installGitShim sets PATH, which is process-wide; t.Setenv forbids t.Parallel.
	marks := t.TempDir()
	started, term := filepath.Join(marks, "started"), filepath.Join(marks, "term")
	installGitShim(t, "#!/bin/sh\n"+
		"trap 'printf term > \""+term+"\"; exit 143' TERM\n"+
		": > \""+started+"\"\n"+
		"while :; do sleep 0.01; done\n")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := runGitOutput(ctx, "", nil, "checkout", "-B", "main", "origin/main")
		done <- err
	}()
	waitForFile(t, started, 10*time.Second)

	cancel()
	var err error
	select {
	case err = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("runGitOutput did not return after its context was cancelled")
	}
	if err == nil {
		t.Fatal("runGitOutput returned nil for a git stopped by cancellation")
	}
	if raw, readErr := os.ReadFile(term); readErr != nil || string(raw) != "term" {
		t.Fatalf("git was not sent SIGTERM on cancellation (marker %q, %v); err = %v", raw, readErr, err)
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 143 {
		t.Fatalf("git did not exit on SIGTERM by its own status 143 (a kill reports -1): err = %v", err)
	}
}

// TestStopGitGracefullyKillsAfterGrace proves the other half of the stop: a
// child that ignores the graceful signal is killed once grace has passed, so a
// read verb cannot hang on a git that will not exit (the reason the per-mirror
// timeout exists).
func TestStopGitGracefullyKillsAfterGrace(t *testing.T) {
	t.Parallel()
	const grace = 150 * time.Millisecond
	started := filepath.Join(t.TempDir(), "started")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", `trap '' TERM; : > "$0"; exec sleep 30`, started)
	stopGitGracefully(cmd, grace)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitForFile(t, started, 10*time.Second)

	stoppedAt := time.Now()
	cancel()
	err := cmd.Wait()
	elapsed := time.Since(stoppedAt)
	if err == nil {
		t.Fatal("Wait returned nil for a process stopped by cancellation")
	}
	status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() || status.Signal() != syscall.SIGKILL {
		t.Fatalf("process state %v: want killed by SIGKILL after ignoring SIGTERM", cmd.ProcessState)
	}
	if elapsed < grace {
		t.Fatalf("killed after %s, before the %s grace: the graceful signal was skipped", elapsed, grace)
	}
	if elapsed > grace+5*time.Second {
		t.Fatalf("killed after %s: the grace did not bound the wait", elapsed)
	}
}

// gatedCheckoutShim writes a `git` that passes every call to the real git,
// except that `checkout` first announces itself and then waits for a go file.
// A SIGTERM while it waits is recorded. This makes "the fetch has completed,
// then the deadline passed, then the checkout ran" an ordering the test
// controls instead of a race against a slow network.
func gatedCheckoutShim(t *testing.T) (started, goFile, term string) {
	t.Helper()
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("find git: %v", err)
	}
	marks := t.TempDir()
	started, goFile, term = filepath.Join(marks, "checkout-started"), filepath.Join(marks, "go"), filepath.Join(marks, "term")
	installGitShim(t, "#!/bin/sh\n"+
		"if [ \"$1\" = checkout ]; then\n"+
		"  trap 'printf term > \""+term+"\"; exit 143' TERM\n"+
		"  : > \""+started+"\"\n"+
		"  while [ ! -e \""+goFile+"\" ]; do sleep 0.01; done\n"+
		"fi\n"+
		"exec \""+realGit+"\" \"$@\"\n")
	return started, goFile, term
}

// seedMirrorMissingManifest clones the fixture with the real git, then deletes
// a tracked file, so only a checkout that actually runs puts it back.
func seedMirrorMissingManifest(t *testing.T) (dest, remote, manifest string) {
	t.Helper()
	fx := spacefixture.New(t, "axon")
	dest = filepath.Join(t.TempDir(), "mirror")
	if err := CloneOrFetch(context.Background(), dest, fx.RemoteURL(), host.Credential{}); err != nil {
		t.Fatalf("seed clone: %v", err)
	}
	manifest = filepath.Join(dest, "space.yaml")
	if err := os.Remove(manifest); err != nil {
		t.Fatalf("remove tracked file: %v", err)
	}
	return dest, fx.RemoteURL(), manifest
}

// TestCloneOrFetchCheckoutOutlivesTheFetchDeadline is fb-20261204-1f37b6's
// trigger: internal/cache gives a refresh 5s covering BOTH the network fetch
// and the local checkout, so a slow fetch left the checkout a sliver and it
// was killed mid-write holding index.lock. Once the fetch has landed, the
// caller's deadline passing must not stop the checkout.
func TestCloneOrFetchCheckoutOutlivesTheFetchDeadline(t *testing.T) {
	// reason: gatedCheckoutShim sets PATH, which is process-wide; t.Setenv forbids t.Parallel.
	dest, remote, manifest := seedMirrorMissingManifest(t)
	started, goFile, term := gatedCheckoutShim(t)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- CloneOrFetch(ctx, dest, remote, host.Credential{}) }()

	waitForFile(t, started, 10*time.Second) // the fetch completed inside the deadline
	<-ctx.Done()                            // then the caller's whole budget is spent
	if err := os.WriteFile(goFile, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("CloneOrFetch = %v: a checkout that started after the fetch landed must not die with the caller's deadline", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("CloneOrFetch did not return")
	}
	if _, err := os.Stat(term); err == nil {
		t.Error("the checkout was signalled although only the deadline passed")
	}
	if _, err := os.Stat(manifest); err != nil {
		t.Errorf("the checkout did not run: %v", err)
	}
}

// TestCloneOrFetchCheckoutStopsOnCancellation is the other side of the same
// line: a CANCELLED caller (Ctrl-C, a server shutting down) still stops the
// local step at once, and the git in it is stopped with SIGTERM.
func TestCloneOrFetchCheckoutStopsOnCancellation(t *testing.T) {
	// reason: gatedCheckoutShim sets PATH, which is process-wide; t.Setenv forbids t.Parallel.
	dest, remote, manifest := seedMirrorMissingManifest(t)
	started, _, term := gatedCheckoutShim(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- CloneOrFetch(ctx, dest, remote, host.Credential{}) }()

	waitForFile(t, started, 10*time.Second)
	stoppedAt := time.Now()
	cancel()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("CloneOrFetch = nil for a cancelled caller")
		}
	case <-time.After(15 * time.Second):
		t.Fatal("CloneOrFetch did not return after cancellation")
	}
	if elapsed := time.Since(stoppedAt); elapsed >= gitStopGrace {
		t.Errorf("cancellation took %s to stop the checkout, want < %s", elapsed, gitStopGrace)
	}
	if raw, err := os.ReadFile(term); err != nil || !strings.Contains(string(raw), "term") {
		t.Errorf("the checkout was not stopped with SIGTERM (marker %q, %v)", raw, err)
	}
	if _, err := os.Stat(manifest); err == nil {
		t.Error("the checkout ran to completion although the caller cancelled")
	}
}
