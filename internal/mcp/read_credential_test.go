package mcp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/host"
	"github.com/ydnikolaev/a2ahub/internal/space"
)

// credentialRig is one project with a space on this machine and a GitHub
// space whose machine-config credential is a `cmd:` reference — the shape
// `a2a connect` seeds. The command appends one line to marker per run, so the
// marker is the proof of whether a credential was ever resolved.
type credentialRig struct {
	cfg     space.ProjectConfig
	machine space.MachineConfig
	paths   Paths
	open    host.Opener
	marker  string
}

const rigToken = "cmd-minted-token"

// newCredentialRig builds the rig. reason for callers not being parallel:
// each test writes a script and execs it at once (ETXTBSY on Linux when
// another goroutine forks while the script is open for write) and clears the
// env token override.
func newCredentialRig(t *testing.T) credentialRig {
	t.Helper()
	t.Setenv("A2A_TOKEN_GH_SPACE", "")
	dir := t.TempDir()
	marker := filepath.Join(dir, "cmd-ran.log")
	script := filepath.Join(dir, "mint-token.sh")
	body := "#!/bin/sh\necho ran >> " + marker + "\necho " + rigToken + "\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("write credential script: %v", err)
	}
	const localURL, ghURL = "/srv/local-space.git", "https://github.com/acme/space.git"
	local := host.FixedOpener(&host.FakeHost{Caps: &host.Capabilities{NeedsCredential: false}})
	remote := host.FixedOpener(&host.FakeHost{Caps: &host.Capabilities{NeedsCredential: true}})
	root := t.TempDir()
	return credentialRig{
		cfg: space.ProjectConfig{System: "axon", Spaces: []space.Ref{
			{ID: "local-space", RepoURL: localURL},
			{ID: "gh-space", RepoURL: ghURL},
		}},
		machine: space.MachineConfig{Credentials: map[string]string{
			"local-space": "cmd:" + script,
			"gh-space":    "cmd:" + script,
		}},
		paths: Paths{ProjectRoot: root},
		open: func(raw string) (host.Host, host.Repo, error) {
			if raw == localURL {
				return local(raw)
			}
			return remote(raw)
		},
		marker: marker,
	}
}

// ran reports how many times the credential command has run.
func (r credentialRig) ran(t *testing.T) int {
	t.Helper()
	raw, err := os.ReadFile(r.marker)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return len(strings.Split(strings.TrimSpace(string(raw)), "\n"))
}

// TestBuildStoreResolvesNoCredentialUntilItFetches pins the lazy read side:
// building the MCP read store, and reading from it without a fetch, never runs
// the machine config's credential command; a fetch resolves it once, for the
// space whose host needs one only.
func TestBuildStoreResolvesNoCredentialUntilItFetches(t *testing.T) {
	// reason: t.Setenv (the A2A_TOKEN_* override) and exec of a just-written
	// script cannot run in a parallel test.
	rig := newCredentialRig(t)
	store, err := buildStore(rig.cfg, rig.machine, rig.paths, testBuild("0.0.1-test"), rig.open)
	if err != nil {
		t.Fatalf("buildStore: %v", err)
	}
	if n := rig.ran(t); n != 0 {
		t.Fatalf("building the read store ran the credential command %d times, want 0", n)
	}
	for _, sm := range store.SpaceMirrors() {
		if sm.Credential != (host.Credential{}) {
			t.Fatalf("space %q carries a static credential at build, want none (lazy resolver only)", sm.SpaceID)
		}
	}

	// A read that does not fetch.
	if _, err := store.Inbox(context.Background(), false); err != nil {
		t.Fatalf("Inbox: %v", err)
	}
	if n := rig.ran(t); n != 0 {
		t.Fatalf("a read that does not fetch ran the credential command %d times, want 0", n)
	}

	// A path that fetches: make both mirrors refreshable and stale.
	for _, ref := range rig.cfg.Spaces {
		dir := space.ResolveMirrorLocation(rig.paths.ProjectRoot, ref, rig.machine)
		if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var mu sync.Mutex
	got := map[string]host.Credential{}
	store.SetCloneOrFetchForTest(func(_ context.Context, dir, _ string, c host.Credential) error {
		mu.Lock()
		defer mu.Unlock()
		got[filepath.Base(dir)] = c
		return nil
	})
	store.SyncIfStale(context.Background())

	mu.Lock()
	defer mu.Unlock()
	if c := got["gh-space"]; c.Token != rigToken {
		t.Errorf("fetch of the GitHub space carried token %q, want %q", c.Token, rigToken)
	}
	if c, ok := got["local-space"]; !ok || c.Token != "" {
		t.Errorf("fetch of the local space: fetched=%v token=%q, want fetched with no token", ok, c.Token)
	}
	if n := rig.ran(t); n != 1 {
		t.Errorf("credential command ran %d times across the fetch, want 1 (the GitHub space only)", n)
	}
}

// TestLazyReadCredentialSkipsALocalSpace pins the resolver the per-call mirror
// refresh (SetPreCall) and the read Store share: a space whose host needs no
// credential never runs the credential command, a GitHub space runs it once
// per resolution.
func TestLazyReadCredentialSkipsALocalSpace(t *testing.T) {
	// reason: t.Setenv (the A2A_TOKEN_* override) and exec of a just-written
	// script cannot run in a parallel test.
	rig := newCredentialRig(t)
	resolve := lazyReadCredential(rig.cfg, rig.machine, rig.open)
	if c := resolve(context.Background(), "local-space"); c.Token != "" {
		t.Errorf("local space resolved token %q, want none", c.Token)
	}
	if n := rig.ran(t); n != 0 {
		t.Fatalf("resolving a local space ran the credential command %d times, want 0", n)
	}
	if c := resolve(context.Background(), "gh-space"); c.Token != rigToken {
		t.Errorf("GitHub space resolved token %q, want %q", c.Token, rigToken)
	}
	if n := rig.ran(t); n != 1 {
		t.Errorf("resolving the GitHub space ran the credential command %d times, want 1", n)
	}
}
