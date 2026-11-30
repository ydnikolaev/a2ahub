package cli_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/ydnikolaev/a2ahub/internal/cli"
	"github.com/ydnikolaev/a2ahub/internal/space"
	"github.com/ydnikolaev/a2ahub/testkit/gitfixture"
	"github.com/ydnikolaev/a2ahub/testkit/spacefixture"
)

// renameSystemOnOrigin rewrites one participant of the fixture space the way a
// landed `a2a space rename-system` does, and pushes it.
func renameSystemOnOrigin(t *testing.T, fx *spacefixture.Fixture, from, to string) {
	t.Helper()
	clone := fx.Clone(from)
	path := filepath.Join(clone, "space.yaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(string(raw), "system: "+from+"\n", "system: "+to+"\n", 1)
	edited = strings.Replace(edited, "section: "+from+"\n", "section: "+to+"\n", 1)
	edited = strings.Replace(edited, "joined: \"2026-01-01\"\n", "joined: \"2026-01-01\"\n    previous_ids:\n      - "+from+"\n", 1)
	if err := os.WriteFile(path, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"add", "space.yaml"},
		{"-c", "user.name=t", "-c", "user.email=t@a2a.local", "commit", "-m", "rename-system"},
		{"push", "origin", "HEAD:main"},
	} {
		cmd := exec.Command("git", gitfixture.Args(args...)...)
		cmd.Dir = clone
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

// connectedAs connects a project to the fixture and gives its config the system
// id, returning the config and machine paths and the project directory.
func connectedAs(t *testing.T, fx *spacefixture.Fixture, system string) (cfgPath, machinePath, dir string) {
	t.Helper()
	dir = t.TempDir()
	cfgPath = filepath.Join(dir, ".a2a", "config.yaml")
	machinePath = filepath.Join(dir, "machine.yaml")
	connect := cli.NewConnectCommand(cfgPath, machinePath, dir)
	ioc, _, _ := newIO()
	if code := connect.Run(context.Background(), []string{fx.RemoteURL()}, ioc); code != 0 {
		t.Fatalf("connect: code = %d", code)
	}
	cfg, err := space.LoadProjectConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg.System = system
	raw, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return cfgPath, machinePath, dir
}

func runSyncAs(t *testing.T, cfgPath, machinePath, dir string, probe func(string) bool) (int, string, string) {
	t.Helper()
	return runSyncWith(t, cfgPath, machinePath, dir, probe, nil)
}

// runSyncWith is runSyncAs with a hook to adjust the command before it runs.
func runSyncWith(t *testing.T, cfgPath, machinePath, dir string, probe func(string) bool, configure func(*cli.SyncCommand)) (int, string, string) {
	t.Helper()
	sync := cli.NewSyncCommand(cfgPath, machinePath, dir, &recordingPendingMarker{})
	sync.SetRefreshUpdateForTest(func(context.Context) {})
	sync.SetCacheDir(filepath.Join(dir, ".a2a", "cache"))
	if probe != nil {
		sync.SetHostProbe(probe)
	}
	if configure != nil {
		configure(sync)
	}
	io2, out, errOut := newIO()
	code := sync.Run(context.Background(), nil, io2)
	return code, out.String(), errOut.String()
}

// TestSyncHealsThisSystemAfterAParticipantRename: a checkout whose config still
// says the old system id (a second checkout of the renamed repository) is
// brought to the id the manifest says it became, in one sync, naming it; a
// second sync changes nothing.
func TestSyncHealsThisSystemAfterAParticipantRename(t *testing.T) {
	t.Parallel()
	fx := spacefixture.New(t, "axon")
	cfgPath, machinePath, dir := connectedAs(t, fx, "axon")
	renameSystemOnOrigin(t, fx, "axon", "gamma")

	code, stdout, stderr := runSyncAs(t, cfgPath, machinePath, dir, func(string) bool { return true })
	if code != 0 || !strings.Contains(stdout, "this system was renamed axon -> gamma") {
		t.Fatalf("sync: code = %d stdout = %q stderr = %q, want the heal named", code, stdout, stderr)
	}
	cfg, err := space.LoadProjectConfig(cfgPath)
	if err != nil || cfg.System != "gamma" || len(cfg.Spaces) != 1 {
		t.Fatalf("config = %+v, %v; want system gamma and the connected space kept", cfg, err)
	}
	before, _ := os.ReadFile(cfgPath)
	code, stdout, stderr = runSyncAs(t, cfgPath, machinePath, dir, func(string) bool { return true })
	if code != 0 || strings.Contains(stdout, "was renamed") {
		t.Fatalf("second sync: code = %d stdout = %q stderr = %q, want a plain refresh", code, stdout, stderr)
	}
	if after, _ := os.ReadFile(cfgPath); string(after) != string(before) {
		t.Fatalf("the second sync rewrote the config:\n%s", after)
	}
}

// TestSyncDoesNotHealTheOwnSystemOfASpaceThatIsNotOnThisMachine: a space on a
// host (or one whose host is unknown) never re-keys this repository's system;
// the reason is named on stderr.
func TestSyncDoesNotHealTheOwnSystemOfASpaceThatIsNotOnThisMachine(t *testing.T) {
	t.Parallel()
	for name, probe := range map[string]func(string) bool{
		"hosted":        func(string) bool { return false },
		"probe not set": nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fx := spacefixture.New(t, "axon")
			cfgPath, machinePath, dir := connectedAs(t, fx, "axon")
			renameSystemOnOrigin(t, fx, "axon", "gamma")
			before, _ := os.ReadFile(cfgPath)

			code, stdout, stderr := runSyncAs(t, cfgPath, machinePath, dir, probe)
			if code != 0 || strings.Contains(stdout, "was renamed") || !strings.Contains(stderr, "not on this machine") {
				t.Fatalf("sync: code = %d stdout = %q stderr = %q, want no heal and the reason named", code, stdout, stderr)
			}
			if after, _ := os.ReadFile(cfgPath); string(after) != string(before) {
				t.Fatalf("config changed:\n%s", after)
			}
		})
	}
}

// TestSyncLeavesASystemTheManifestDoesNotExplainAlone: a config system that is
// still a participant, or that no participant lists as a previous id, is not
// the heal's to touch.
func TestSyncLeavesASystemTheManifestDoesNotExplainAlone(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		system string
		rename bool
	}{
		"still a participant": {system: "beta", rename: true},
		"an unrelated system": {system: "stranger", rename: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fx := spacefixture.New(t, "axon", "beta")
			cfgPath, machinePath, dir := connectedAs(t, fx, tc.system)
			if tc.rename {
				renameSystemOnOrigin(t, fx, "axon", "gamma")
			}
			before, _ := os.ReadFile(cfgPath)
			code, stdout, stderr := runSyncAs(t, cfgPath, machinePath, dir, func(string) bool { return true })
			if code != 0 || strings.Contains(stdout, "was renamed") {
				t.Fatalf("sync: code = %d stdout = %q stderr = %q, want no heal", code, stdout, stderr)
			}
			if after, _ := os.ReadFile(cfgPath); string(after) != string(before) {
				t.Fatalf("config changed:\n%s", after)
			}
		})
	}
}

// editOriginManifest applies edit to the fixture's space.yaml and pushes it.
func editOriginManifest(t *testing.T, fx *spacefixture.Fixture, as string, edit func(string) string) {
	t.Helper()
	clone := fx.Clone(as)
	path := filepath.Join(clone, "space.yaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(edit(string(raw))), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"add", "space.yaml"},
		{"-c", "user.name=t", "-c", "user.email=t@a2a.local", "commit", "-m", "edit manifest"},
		{"push", "origin", "HEAD:main"},
	} {
		cmd := exec.Command("git", gitfixture.Args(args...)...)
		cmd.Dir = clone
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

// TestSyncRefusesToHealAConfigSharedWithAnotherSpace: `.a2a/config.yaml` has one
// `system:` for every connected space, so the heal cannot follow a rename in one
// of them. The refusal names the other space, the config is untouched, and the
// run is not clean (exit 1), so nothing reads a stale id as a finished sync.
func TestSyncRefusesToHealAConfigSharedWithAnotherSpace(t *testing.T) {
	t.Parallel()
	fx := spacefixture.New(t, "axon")
	other := spacefixture.New(t, "axon")
	cfgPath, machinePath, dir := connectedAs(t, fx, "axon")
	cfg, err := space.LoadProjectConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Spaces = append(cfg.Spaces, space.Ref{ID: "elsewhere", RepoURL: other.RemoteURL()})
	raw, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	renameSystemOnOrigin(t, fx, "axon", "gamma")
	before, _ := os.ReadFile(cfgPath)

	code, stdout, stderr := runSyncAs(t, cfgPath, machinePath, dir, func(string) bool { return true })
	if code != 1 || !strings.Contains(stderr, "elsewhere") || !strings.Contains(stderr, "shared by every space") || strings.Contains(stdout, "was renamed") {
		t.Fatalf("sync: code = %d stdout = %q stderr = %q, want one refusal naming elsewhere and exit 1", code, stdout, stderr)
	}
	if after, _ := os.ReadFile(cfgPath); string(after) != string(before) {
		t.Fatalf("config changed:\n%s", after)
	}
}

// TestSyncDoesNotWriteAnIDTheManifestDoesNotVouchFor: the manifest is data from
// the space, so the id the heal would write is checked first — a well-formed id
// of a participant that is a current member. Anything else is refused by name,
// leaves the config alone, and fails the sync.
func TestSyncDoesNotWriteAnIDTheManifestDoesNotVouchFor(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string]func(string) string{
		"a participant that has left": func(m string) string {
			return strings.Replace(m, "status: active", "status: left", 1)
		},
		"an id that is not an id": func(m string) string {
			return strings.Replace(m, "system: gamma\n", "system: Not_An_ID\n", 1)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fx := spacefixture.New(t, "axon")
			cfgPath, machinePath, dir := connectedAs(t, fx, "axon")
			renameSystemOnOrigin(t, fx, "axon", "gamma")
			editOriginManifest(t, fx, "axon", edit)
			before, _ := os.ReadFile(cfgPath)

			code, stdout, stderr := runSyncAs(t, cfgPath, machinePath, dir, func(string) bool { return true })
			if code != 1 || !strings.Contains(stderr, "which is not a current member") || strings.Contains(stdout, "was renamed") {
				t.Fatalf("sync: code = %d stdout = %q stderr = %q, want a refusal and exit 1", code, stdout, stderr)
			}
			if after, _ := os.ReadFile(cfgPath); string(after) != string(before) {
				t.Fatalf("config changed:\n%s", after)
			}
		})
	}
}

// TestSyncFailsWhenTheHealCannotWriteTheConfig: a heal that was due and could
// not be written leaves the repository on a stale id, so the run says so in its
// exit code and the next sync repeats it.
func TestSyncFailsWhenTheHealCannotWriteTheConfig(t *testing.T) {
	t.Parallel()
	fx := spacefixture.New(t, "axon")
	cfgPath, machinePath, dir := connectedAs(t, fx, "axon")
	renameSystemOnOrigin(t, fx, "axon", "gamma")
	before, _ := os.ReadFile(cfgPath)
	code, stdout, stderr := runSyncWith(t, cfgPath, machinePath, dir, func(string) bool { return true }, func(c *cli.SyncCommand) {
		c.SetWriteFileForTest(func(string, []byte, os.FileMode) error { return errors.New("disk full") })
	})
	if code != 1 || !strings.Contains(stderr, "the config could not be updated") || !strings.Contains(stderr, "disk full") || strings.Contains(stdout, "was renamed") {
		t.Fatalf("sync: code = %d stdout = %q stderr = %q, want the write failure named and exit 1", code, stdout, stderr)
	}
	if after, _ := os.ReadFile(cfgPath); string(after) != string(before) {
		t.Fatalf("config changed:\n%s", after)
	}
}
