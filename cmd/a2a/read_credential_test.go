package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/cli"
	"github.com/ydnikolaev/a2ahub/internal/space"
)

// withLoggingGH puts a fake `gh` first on PATH that answers `auth token` with
// token and appends one line to the returned log file per invocation. The rest
// of PATH stays, because opening a local space probes it with git.
func withLoggingGH(t *testing.T, token string) (logPath string) {
	t.Helper()
	dir := t.TempDir()
	logPath = filepath.Join(dir, "gh-calls.log")
	script := "#!/bin/sh\necho \"$@\" >> '" + logPath + "'\necho " + token + "\n"
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
		t.Fatalf("write fake gh: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return logPath
}

// ghCalls reads how many times the fake gh ran.
func ghCalls(t *testing.T, logPath string) int {
	t.Helper()
	raw, err := os.ReadFile(logPath)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return len(strings.Split(strings.TrimSpace(string(raw)), "\n"))
}

// TestLazyReadCredential pins the read side's credential contract at its wiring:
// the credential is resolved only for a space whose host needs one, with the
// same precedence the eager read side had (env token first, then the machine's
// gh login), and a space on this machine never starts `gh`.
func TestLazyReadCredential(t *testing.T) {
	// reason: t.Setenv (PATH, the A2A_TOKEN_* override) cannot run in a parallel test.
	rig := newLocalSpaceRig(t)
	cfg := space.ProjectConfig{System: "axon", Spaces: []space.Ref{
		{ID: "on-this-machine", RepoURL: rig.origin},
		{ID: "gh-space", RepoURL: "https://github.com/acme/space.git"},
	}}
	p := paths{projectRoot: t.TempDir()}
	t.Setenv("A2A_TOKEN_GH_SPACE", "")
	logPath := withLoggingGH(t, "gh-login-secret")
	resolve := lazyReadCredential(p, cfg, space.MachineConfig{})

	if got := resolve(t.Context(), "on-this-machine"); got.Token != "" {
		t.Fatalf("a local space resolved a credential %q, want none", got.Token)
	}
	if n := ghCalls(t, logPath); n != 0 {
		t.Fatalf("resolving a local space's credential ran gh %d times, want 0", n)
	}

	if got := resolve(t.Context(), "gh-space"); got.Token != "gh-login-secret" {
		t.Fatalf("a GitHub space resolved %q, want the gh login %q", got.Token, "gh-login-secret")
	}
	if n := ghCalls(t, logPath); n != 1 {
		t.Fatalf("gh ran %d times for the GitHub space, want 1", n)
	}

	t.Setenv("A2A_TOKEN_GH_SPACE", "env-secret")
	if got := resolve(t.Context(), "gh-space"); got.Token != "env-secret" {
		t.Fatalf("a GitHub space resolved %q with the env override set, want %q", got.Token, "env-secret")
	}
	if n := ghCalls(t, logPath); n != 1 {
		t.Fatalf("the env override still ran gh: %d calls in total, want 1", n)
	}
}

// TestSpaceJoinOnALocalSpaceResolvesNoCredential: a mirror refresh ahead of a
// write asks the space's host first, so a space on this machine never reads a
// credential and never starts `gh`.
func TestSpaceJoinOnALocalSpaceResolvesNoCredential(t *testing.T) {
	// reason: t.Setenv (PATH, HOME) and t.Chdir cannot run in a parallel test.
	rig := newLocalSpaceRig(t)
	root := rig.clones["beta"]
	cfgPath := filepath.Join(root, ".a2a", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	raw := "system: axon\nspaces:\n  - id: on-this-machine\n    repo_url: " + rig.origin + "\n"
	if err := os.WriteFile(cfgPath, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	t.Setenv("HOME", root) // no machine config of the developer's own
	t.Setenv("A2A_TOKEN_ON_THIS_MACHINE", "")
	logPath := withLoggingGH(t, "gh-login-secret")

	cmd := &cli.SpaceCommand{}
	if err := wireSpaceWrite(t.Context(), cmd, "join", nil); err != nil {
		t.Fatalf("wireSpaceWrite(join): %v", err)
	}
	if cmd.HostCfg.Credential.Token != "" {
		t.Fatalf("a local space resolved a credential %q, want none", cmd.HostCfg.Credential.Token)
	}
	if n := ghCalls(t, logPath); n != 0 {
		t.Fatalf("space join on a local space ran gh %d times, want 0", n)
	}
}

// TestBuildStoreResolvesNoCredential is the user-facing half: building the read
// store, which every read verb and the update advisory do, resolves nothing.
// Credentials are resolved only when the store fetches.
func TestBuildStoreResolvesNoCredential(t *testing.T) {
	// reason: t.Setenv (PATH) cannot run in a parallel test.
	rig := newLocalSpaceRig(t)
	root := rig.clones["beta"]
	cfgPath := filepath.Join(root, ".a2a", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	raw := "system: axon\nspaces:\n  - id: on-this-machine\n    repo_url: " + rig.origin +
		"\n  - id: gh-space\n    repo_url: https://github.com/acme/space.git\n"
	if err := os.WriteFile(cfgPath, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	logPath := withLoggingGH(t, "gh-login-secret")

	store, err := buildStore(t.Context(), paths{
		projectRoot: root, projectConfig: cfgPath, machineConfig: filepath.Join(root, "machine.yaml"),
	})
	if err != nil {
		t.Fatalf("buildStore: %v", err)
	}
	if got := len(store.SpaceMirrors()); got != 2 {
		t.Fatalf("store has %d spaces, want 2", got)
	}
	if errs := store.SyncIfStale(t.Context()); len(errs) != 0 { // no mirrors on disk: nothing to fetch
		t.Fatalf("SyncIfStale: %v", errs)
	}
	if n := ghCalls(t, logPath); n != 0 {
		t.Fatalf("building the read store ran gh %d times, want 0", n)
	}
}
