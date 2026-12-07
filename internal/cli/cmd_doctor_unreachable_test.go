package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/host"
	"github.com/ydnikolaev/a2ahub/internal/space"
)

// --- doctorCheckAddresseesReachable ("addressees reachable" row) -------------
//
// The row that names every open request whose addressee reaches no inbox. The
// judgement lives in cache.Store.UnreachableAddressees (its own tests); these
// cases pin the row's three outcomes and that none of them changes doctor's exit
// code.

// reachableSpaceYAML lists one participant renamed away from a hyphenated id and
// one that has left.
const reachableSpaceYAML = `schema: space/v1
space: getvisa
min_binary_version: 0.0.0
participants:
  - system: axon
    org: axon-org
    section: axon
    owners: [axon-human]
    status: active
    joined: 2026-01-01
  - system: ideasresearch
    org: ideas-org
    section: ideasresearch
    owners: [ideas-human]
    status: active
    joined: 2026-01-01
    previous_ids: [ideas-research]
  - system: gone
    org: gone-org
    section: gone
    owners: [gone-human]
    status: left
    joined: 2026-01-01
`

func writeReachableMirror(t *testing.T, dir string, requests map[string]string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "space.yaml"), []byte(reachableSpaceYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	for id, to := range requests {
		path := filepath.Join(dir, "axon", "exchanges", id+".md")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		doc := "---\nschema: envelope/v1\nid: " + id + "\ntype: work_request\ntitle: t\nspace: getvisa\nfrom: axon\nto: " + to + "\n---\nbody\n"
		if err := os.WriteFile(path, []byte(doc), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func reachableDoctor(dir string) *DoctorCommand {
	cmd := newTestDoctorCommand()
	cmd.readFile = os.ReadFile
	cmd.resolveMirror = func(string, space.Ref, space.MachineConfig) string { return dir }
	return cmd
}

func TestDoctorCheckAddresseesReachable(t *testing.T) {
	t.Parallel()
	cfg := space.ProjectConfig{Spaces: []space.Ref{{ID: "getvisa"}}}

	t.Run("zero connected spaces passes with no detail", func(t *testing.T) {
		t.Parallel()
		status, detail := newTestDoctorCommand().doctorCheckAddresseesReachable(context.Background(), space.ProjectConfig{}, space.MachineConfig{})
		if status != doctorCheckPass || detail != "" {
			t.Fatalf("got %s %q, want PASS with no detail", status, detail)
		}
	})

	t.Run("every open request reaches somebody: PASS", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		writeReachableMirror(t, dir, map[string]string{
			"XW-axon-20261201-aaa1": "[ideasresearch]",
			"XW-axon-20261201-aaa2": "[ideas-research]", // the previous id the participant owns
			"XW-axon-20261201-aaa3": "all",
		})
		status, detail := reachableDoctor(dir).doctorCheckAddresseesReachable(context.Background(), cfg, space.MachineConfig{})
		if status != doctorCheckPass || detail != "" {
			t.Fatalf("got %s %q, want PASS with no detail (a request to a renamed participant's old id reaches it)", status, detail)
		}
	})

	t.Run("an unreachable addressee: WARN naming the request, the address and why", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		writeReachableMirror(t, dir, map[string]string{
			"XW-axon-20261201-bbb1": "[my-project]",
			"XW-axon-20261201-bbb2": "[gone]",
			"XW-axon-20261201-bbb3": "[ideas-research]",
		})
		status, detail := reachableDoctor(dir).doctorCheckAddresseesReachable(context.Background(), cfg, space.MachineConfig{})
		if status != doctorCheckWarn {
			t.Fatalf("status = %s (%q), want WARN", status, detail)
		}
		for _, want := range []string{
			"XW-axon-20261201-bbb1 to my-project: unknown id",
			"XW-axon-20261201-bbb2 to gone: participant left",
		} {
			if !strings.Contains(detail, want) {
				t.Errorf("detail = %q, want it to contain %q", detail, want)
			}
		}
		if strings.Contains(detail, "bbb3") {
			t.Errorf("detail = %q names a request whose addressee is a previous id the participant owns", detail)
		}
	})

	t.Run("a mirror that cannot be read: UNVERIFIED, never PASS", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir() // no space.yaml
		status, detail := reachableDoctor(dir).doctorCheckAddresseesReachable(context.Background(), cfg, space.MachineConfig{})
		if status != doctorCheckUnverified || !strings.Contains(detail, "getvisa: space.yaml could not be read") {
			t.Fatalf("got %s %q, want UNVERIFIED naming the space", status, detail)
		}
		// The cause rides along: a permission error and a missing mirror are
		// different repairs.
		if want := filepath.Join(dir, "space.yaml"); !strings.Contains(detail, want) {
			t.Errorf("detail = %q, want it to carry the read error naming %q", detail, want)
		}
	})

	t.Run("a manifest that cannot be parsed: UNVERIFIED", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "space.yaml"), []byte("participants: [unterminated\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		status, detail := reachableDoctor(dir).doctorCheckAddresseesReachable(context.Background(), cfg, space.MachineConfig{})
		if status != doctorCheckUnverified || !strings.Contains(detail, "getvisa: space.yaml could not be parsed") {
			t.Fatalf("got %s %q, want UNVERIFIED naming the space", status, detail)
		}
	})

	t.Run("Run prints the row and a WARN does not fail doctor", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		writeReachableMirror(t, dir, map[string]string{"XW-axon-20261201-ccc1": "[my-project]"})
		// The rest of the fleet green, so the exit code isolates THIS row.
		if err := os.MkdirAll(filepath.Join(dir, ".github", "workflows"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".github", "workflows", "a2a-validate.yml"), []byte("name: a2a-validate\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := reachableDoctor(dir)
		cmd.resolveCredential = func(context.Context, string, space.CredentialReference) (host.Credential, error) {
			return host.Credential{Token: "test-token"}, nil
		}
		cmd.loadProjectConfig = func(string) (space.ProjectConfig, error) {
			return space.ProjectConfig{Spaces: []space.Ref{{ID: "getvisa", RepoURL: "https://example.invalid/getvisa.git"}}}, nil
		}
		cmd.loadMachineConfig = func(string) (space.MachineConfig, error) { return space.MachineConfig{}, nil }
		cmd.lookupGit = func() error { return nil }
		cmd.cloneOrFetch = func(context.Context, string, string, host.Credential) error { return nil }

		var stdout, stderr bytes.Buffer
		code := cmd.Run(context.Background(), nil, IO{Stdout: &stdout, Stderr: &stderr})
		if code != 0 {
			t.Fatalf("exit code = %d, want 0 (an advisory row must not fail doctor); stdout=%s stderr=%s", code, stdout.String(), stderr.String())
		}
		if !strings.Contains(stdout.String(), "addressees reachable: WARN: getvisa: XW-axon-20261201-ccc1 to my-project: unknown id") {
			t.Fatalf("stdout missing the WARN line; got %q", stdout.String())
		}
	})
}
