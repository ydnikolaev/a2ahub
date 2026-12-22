package cli_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/cli"
	"github.com/ydnikolaev/a2ahub/internal/space"
	"github.com/ydnikolaev/a2ahub/testkit/spacefixture"
)

// TestSyncFetchesAllConnectedMirrors: sync fetches every connected
// space's mirror and calls the cache-refresh seam for each.
func TestSyncFetchesAllConnectedMirrors(t *testing.T) {
	t.Parallel()
	fx := spacefixture.New(t, "axon")
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".a2a", "config.yaml")
	machinePath := filepath.Join(dir, "machine.yaml")

	connect := cli.NewConnectCommand(cfgPath, machinePath, dir)
	io1, _, _ := newIO()
	if code := connect.Run(context.Background(), []string{fx.RemoteURL()}, io1); code != 0 {
		t.Fatalf("connect: code = %d", code)
	}

	pending := &recordingPendingMarker{}
	sync := cli.NewSyncCommand(cfgPath, machinePath, dir, pending)
	// Hermetic: NewSyncCommand's real default refreshUpdate would otherwise
	// hit the live GitHub API + the real machine update-check cache (spec 19
	// T3(b)) — this test is not about that seam, so it neuters it (same
	// pattern as TestSyncRefreshesUpdateCache's own override, minus the
	// call-counting).
	sync.SetRefreshUpdateForTest(func(context.Context) {})
	io2, out, errOut := newIO()
	code := sync.Run(context.Background(), nil, io2)
	if code != 0 {
		t.Fatalf("sync: code = %d; stdout=%s stderr=%s", code, out.String(), errOut.String())
	}
	if len(pending.calls) != 1 {
		t.Fatalf("expected exactly one cache-refresh seam call, got %d", len(pending.calls))
	}
	if len(pending.reconcileCalls) != 1 || pending.reconcileCalls[0].spaceID != "fixture-space" || pending.reconcileCalls[0].mirrorDir == "" {
		t.Fatalf("pending reconciliation calls = %+v, want refreshed fixture-space mirror", pending.reconcileCalls)
	}
}

func TestSyncNoConnectedSpaces(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".a2a", "config.yaml")
	machinePath := filepath.Join(dir, "machine.yaml")
	pending := &recordingPendingMarker{}
	sync := cli.NewSyncCommand(cfgPath, machinePath, dir, pending)
	sync.SetRefreshUpdateForTest(func(context.Context) {}) // hermetic: see TestSyncFetchesAllConnectedMirrors's comment

	io, out, _ := newIO()
	code := sync.Run(context.Background(), nil, io)
	if code != 0 {
		t.Fatalf("code = %d, want 0 (no connected spaces is trivially synced)", code)
	}
	if out.Len() == 0 {
		t.Fatal("expected an informational message")
	}
	if len(pending.calls) != 0 {
		t.Fatalf("expected zero seam calls with no connected spaces, got %d", len(pending.calls))
	}
}

// TestSyncRefreshesUpdateCache is spec 19 T3(b): `a2a sync` is already the
// consented network verb, so it refreshes the update-check cache
// synchronously, exactly once, after the mirror-refresh loop.
func TestSyncRefreshesUpdateCache(t *testing.T) {
	t.Parallel()
	fx := spacefixture.New(t, "axon")
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".a2a", "config.yaml")
	machinePath := filepath.Join(dir, "machine.yaml")

	connect := cli.NewConnectCommand(cfgPath, machinePath, dir)
	io1, _, _ := newIO()
	if code := connect.Run(context.Background(), []string{fx.RemoteURL()}, io1); code != 0 {
		t.Fatalf("connect: code = %d", code)
	}

	pending := &recordingPendingMarker{}
	sync := cli.NewSyncCommand(cfgPath, machinePath, dir, pending)
	var refreshCalls int
	sync.SetRefreshUpdateForTest(func(context.Context) { refreshCalls++ })

	io2, out, errOut := newIO()
	code := sync.Run(context.Background(), nil, io2)
	if code != 0 {
		t.Fatalf("sync: code = %d; stdout=%s stderr=%s", code, out.String(), errOut.String())
	}
	if refreshCalls != 1 {
		t.Fatalf("refreshUpdate calls = %d, want exactly 1", refreshCalls)
	}
}

// TestSyncRefreshesUpdateCacheEvenWithNoConnectedSpaces asserts the T3(b)
// refresh is not gated on any connected space (the update-check cache tracks
// the product binary's own release, independent of any space).
func TestSyncRefreshesUpdateCacheEvenWithNoConnectedSpaces(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".a2a", "config.yaml")
	machinePath := filepath.Join(dir, "machine.yaml")
	pending := &recordingPendingMarker{}
	sync := cli.NewSyncCommand(cfgPath, machinePath, dir, pending)
	var refreshCalls int
	sync.SetRefreshUpdateForTest(func(context.Context) { refreshCalls++ })

	io, _, _ := newIO()
	code := sync.Run(context.Background(), nil, io)
	if code != 0 {
		t.Fatalf("code = %d, want 0", code)
	}
	if refreshCalls != 1 {
		t.Fatalf("refreshUpdate calls = %d, want exactly 1", refreshCalls)
	}
}

func TestSyncRefreshesAvatarsBestEffort(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	sync := cli.NewSyncCommand(filepath.Join(dir, "config.yaml"), filepath.Join(dir, "machine.yaml"), dir, cli.NewNoopPendingMarker())
	sync.SetRefreshUpdateForTest(func(context.Context) {})
	var calls int
	sync.SetAvatarRefresher(func(context.Context) error {
		calls++
		return errors.New("github unavailable")
	})

	io, _, stderr := newIO()
	if code := sync.Run(context.Background(), nil, io); code != 0 {
		t.Fatalf("code = %d, avatar cache is an advisory surface", code)
	}
	if calls != 1 {
		t.Fatalf("avatar refresh calls = %d, want one", calls)
	}
	if !strings.Contains(stderr.String(), "keeping cached avatars and monogram fallbacks") {
		t.Fatalf("stderr = %q, want explicit fallback", stderr.String())
	}
}

func TestStatuslineSyncSkipsAvatarRefreshButKeepsUpdateRefresh(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	sync := cli.NewSyncCommand(filepath.Join(dir, "config.yaml"), filepath.Join(dir, "machine.yaml"), dir, cli.NewNoopPendingMarker())
	var updateCalls, avatarCalls int
	var updateHadDeadline bool
	sync.SetRefreshUpdateForTest(func(ctx context.Context) {
		updateCalls++
		_, updateHadDeadline = ctx.Deadline()
	})
	sync.SetAvatarRefresher(func(context.Context) error {
		avatarCalls++
		return nil
	})

	io, _, stderr := newIO()
	if code := sync.Run(context.Background(), []string{"--statusline-refresh"}, io); code != 0 {
		t.Fatalf("code = %d; stderr=%s", code, stderr.String())
	}
	if avatarCalls != 0 {
		t.Fatalf("avatar refresh calls = %d, want zero for prompt-facing refresh", avatarCalls)
	}
	if updateCalls != 1 {
		t.Fatalf("update refresh calls = %d, want one", updateCalls)
	}
	if !updateHadDeadline {
		t.Fatal("prompt-facing update refresh has no bounded deadline")
	}
}

func TestSyncRejectsUnexpectedArgs(t *testing.T) {
	t.Parallel()
	sync := cli.NewSyncCommand("cfg.yaml", "machine.yaml", t.TempDir(), cli.NewNoopPendingMarker())
	io, _, _ := newIO()
	code := sync.Run(context.Background(), []string{"unexpected"}, io)
	if code != 2 {
		t.Fatalf("code = %d, want 2 (usage error)", code)
	}
}

type recordingPendingMarker struct {
	calls          []string
	marked         []string // the artifact id of each call
	reconcileCalls []struct {
		spaceID   string
		mirrorDir string
	}
}

func (m *recordingPendingMarker) MarkPending(_ context.Context, spaceID, artifactID string, _ space.WriteResult) error {
	m.calls = append(m.calls, spaceID)
	m.marked = append(m.marked, artifactID)
	return nil
}

func (m *recordingPendingMarker) ReconcilePending(spaceID, mirrorDir string) error {
	m.reconcileCalls = append(m.reconcileCalls, struct {
		spaceID   string
		mirrorDir string
	}{spaceID: spaceID, mirrorDir: mirrorDir})
	return nil
}
