package cli_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/ydnikolaev/a2ahub/internal/cache"
	"github.com/ydnikolaev/a2ahub/internal/cli"
	"github.com/ydnikolaev/a2ahub/internal/space"
	"github.com/ydnikolaev/a2ahub/testkit/gitfixture"
	"github.com/ydnikolaev/a2ahub/testkit/spacefixture"
)

// renameOnOrigin edits the fixture space's space.yaml in its first clone and
// pushes it, the way a landed `a2a space rename` changes the origin.
func renameOnOrigin(t *testing.T, fx *spacefixture.Fixture, system, from, to, extra string) {
	t.Helper()
	clone := fx.Clone(system)
	path := filepath.Join(clone, "space.yaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(string(raw), "space: "+from, "space: "+to, 1) + extra
	if err := os.WriteFile(path, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"add", "space.yaml"},
		{"-c", "user.name=t", "-c", "user.email=t@a2a.local", "commit", "-m", "rename"},
		{"push", "origin", "HEAD:main"},
	} {
		cmd := exec.Command("git", gitfixture.Args(args...)...)
		cmd.Dir = clone
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

// TestSyncHealsARenamedSpaceWithoutAHandEdit: after `a2a space rename` landed
// on the origin, one `a2a sync` renames the config entry (pinning the mirror
// location to the old id so the mirror is not re-cloned), carries a pending
// write over to the new id, drops the old read projection, uses the new id for
// the rest of the run, and a second sync changes nothing.
func TestSyncHealsARenamedSpaceWithoutAHandEdit(t *testing.T) {
	t.Parallel()
	fx := spacefixture.New(t, "axon")
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".a2a", "config.yaml")
	machinePath := filepath.Join(dir, "machine.yaml")
	cacheDir := filepath.Join(dir, ".a2a", "cache")

	connect := cli.NewConnectCommand(cfgPath, machinePath, dir)
	ioc, _, _ := newIO()
	if code := connect.Run(context.Background(), []string{fx.RemoteURL()}, ioc); code != 0 {
		t.Fatalf("connect: code = %d", code)
	}
	// `connect` records an explicit mirror_location; a config without one is the
	// case the heal must pin, so drop it (sync then clones the default path).
	written, err := space.LoadProjectConfig(cfgPath)
	if err != nil || len(written.Spaces) != 1 {
		t.Fatalf("config after connect = %+v, %v", written, err)
	}
	written.Spaces[0].MirrorLocation = ""
	raw, err := yaml.Marshal(written)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := cache.WriteMarker(cacheDir, "fixture-space", cache.PendingMarker{ArtifactID: "Q-1", Branch: "a2a/q-1", PRNumber: 3, State: "pending-merge"}); err != nil {
		t.Fatal(err)
	}
	proj := filepath.Join(cacheDir, "index", "fixture-space.proj")
	if err := os.MkdirAll(filepath.Dir(proj), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(proj, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldMirror := filepath.Join(dir, ".a2a", "cache", "mirrors", "fixture-space")

	renameOnOrigin(t, fx, "axon", "fixture-space", "renamed-space", "previous_ids:\n  - fixture-space\n")

	pending := &recordingPendingMarker{}
	runSync := func() (int, string, string) {
		sync := cli.NewSyncCommand(cfgPath, machinePath, dir, pending)
		sync.SetRefreshUpdateForTest(func(context.Context) {})
		sync.SetCacheDir(cacheDir)
		sync.SetHostProbe(func(string) bool { return true })
		io2, out, errOut := newIO()
		code := sync.Run(context.Background(), nil, io2)
		return code, out.String(), errOut.String()
	}
	code, stdout, stderr := runSync()
	if code != 0 {
		t.Fatalf("sync: code = %d; stdout=%q stderr=%q", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "the space was renamed to renamed-space") || !strings.Contains(stdout, "sync: renamed-space: refreshed") {
		t.Fatalf("stdout = %q, want the heal reported and the new id used", stdout)
	}
	cfg, err := space.LoadProjectConfig(cfgPath)
	if err != nil || len(cfg.Spaces) != 1 || cfg.Spaces[0].ID != "renamed-space" || cfg.Spaces[0].MirrorLocation != "fixture-space" {
		t.Fatalf("config = %+v, %v; want the entry renamed with its mirror pinned to the old id", cfg.Spaces, err)
	}
	if got := cfg.Spaces[0].PreviousIDs; len(got) != 1 || got[0] != "fixture-space" {
		t.Fatalf("previous_ids = %v, want the old id recorded on the entry (what it resolves through)", got)
	}
	if ref, ok := space.ResolveConnectedSpace(cfg, "fixture-space", space.RecordedPreviousIDs); !ok || ref.ID != "renamed-space" {
		t.Fatalf("the old id resolves to %+v, %v; want renamed-space", ref, ok)
	}
	if len(pending.calls) != 1 || pending.calls[0] != "renamed-space" || pending.reconcileCalls[0].spaceID != "renamed-space" {
		t.Fatalf("seam calls = %v / %+v, want the new id", pending.calls, pending.reconcileCalls)
	}
	if pending.reconcileCalls[0].mirrorDir != oldMirror {
		t.Fatalf("mirror = %q, want the existing %q (no re-clone)", pending.reconcileCalls[0].mirrorDir, oldMirror)
	}
	if moved, err := cache.ReadMarker(cacheDir, "renamed-space", "Q-1"); err != nil || moved.PRNumber != 3 {
		t.Fatalf("pending marker under the new id = %+v, %v", moved, err)
	}
	if left, _ := cache.ReadMarkers(cacheDir, "fixture-space"); len(left) != 0 {
		t.Fatalf("markers left under the old id: %+v", left)
	}
	if _, err := os.Stat(proj); !os.IsNotExist(err) {
		t.Fatalf("the old projection survives: %v", err)
	}

	before, _ := os.ReadFile(cfgPath)
	code, stdout, stderr = runSync()
	if code != 0 || strings.Contains(stdout, "was renamed") {
		t.Fatalf("second sync: code = %d; stdout=%q stderr=%q, want a plain refresh", code, stdout, stderr)
	}
	if after, _ := os.ReadFile(cfgPath); string(after) != string(before) {
		t.Fatalf("the second sync rewrote the config:\n%s", after)
	}
}

// TestSyncDoesNotHealAMismatchThePreviousIDsDoNotExplain: a manifest whose id
// differs from the config's is `a2a connect`'s and doctor's to name; sync
// heals only what the manifest's own previous_ids vouches for.
func TestSyncDoesNotHealAMismatchThePreviousIDsDoNotExplain(t *testing.T) {
	t.Parallel()
	fx := spacefixture.New(t, "axon")
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".a2a", "config.yaml")
	machinePath := filepath.Join(dir, "machine.yaml")

	connect := cli.NewConnectCommand(cfgPath, machinePath, dir)
	ioc, _, _ := newIO()
	if code := connect.Run(context.Background(), []string{fx.RemoteURL()}, ioc); code != 0 {
		t.Fatalf("connect: code = %d", code)
	}
	renameOnOrigin(t, fx, "axon", "fixture-space", "renamed-space", "previous_ids:\n  - someone-else\n")
	before, _ := os.ReadFile(cfgPath)

	sync := cli.NewSyncCommand(cfgPath, machinePath, dir, &recordingPendingMarker{})
	sync.SetRefreshUpdateForTest(func(context.Context) {})
	sync.SetCacheDir(filepath.Join(dir, ".a2a", "cache"))
	sync.SetHostProbe(func(string) bool { return true })
	io2, out, errOut := newIO()
	if code := sync.Run(context.Background(), nil, io2); code != 0 {
		t.Fatalf("sync: code = %d; stdout=%s stderr=%s", code, out.String(), errOut.String())
	}
	if strings.Contains(out.String(), "was renamed") {
		t.Fatalf("stdout = %q, the heal ran on an unexplained mismatch", out.String())
	}
	if after, _ := os.ReadFile(cfgPath); string(after) != string(before) {
		t.Fatalf("config changed:\n%s", after)
	}
}

// TestSyncDoesNotHealASpaceThatIsNotOnThisMachine: a credential is keyed by
// space id, so a manifest on a host must never re-key this project's entry. A
// rename the manifest vouches for is named on stderr and the config is left
// as it is; an unknown probe counts as "not on this machine".
func TestSyncDoesNotHealASpaceThatIsNotOnThisMachine(t *testing.T) {
	t.Parallel()
	for name, probe := range map[string]func(string) bool{
		"hosted":        func(string) bool { return false },
		"probe not set": nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fx := spacefixture.New(t, "axon")
			dir := t.TempDir()
			cfgPath := filepath.Join(dir, ".a2a", "config.yaml")
			machinePath := filepath.Join(dir, "machine.yaml")

			connect := cli.NewConnectCommand(cfgPath, machinePath, dir)
			ioc, _, _ := newIO()
			if code := connect.Run(context.Background(), []string{fx.RemoteURL()}, ioc); code != 0 {
				t.Fatalf("connect: code = %d", code)
			}
			renameOnOrigin(t, fx, "axon", "fixture-space", "renamed-space", "previous_ids:\n  - fixture-space\n")
			before, _ := os.ReadFile(cfgPath)

			sync := cli.NewSyncCommand(cfgPath, machinePath, dir, &recordingPendingMarker{})
			sync.SetRefreshUpdateForTest(func(context.Context) {})
			sync.SetCacheDir(filepath.Join(dir, ".a2a", "cache"))
			if probe != nil {
				sync.SetHostProbe(probe)
			}
			io2, out, errOut := newIO()
			if code := sync.Run(context.Background(), nil, io2); code != 0 {
				t.Fatalf("sync: code = %d; stdout=%s stderr=%s", code, out.String(), errOut.String())
			}
			if strings.Contains(out.String(), "was renamed") || !strings.Contains(errOut.String(), "not on this machine") {
				t.Fatalf("stdout = %q, stderr = %q; want no heal and the reason named", out.String(), errOut.String())
			}
			if after, _ := os.ReadFile(cfgPath); string(after) != string(before) {
				t.Fatalf("config changed:\n%s", after)
			}
		})
	}
}
