package cli_test

import (
	"context"
	"strings"
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/cli"
	"github.com/ydnikolaev/a2ahub/internal/space"
)

// TestContractUnadopt covers `a2a contract unadopt` (fb-20261204-a24f26):
// the verb that removes this system's own consumes.yaml entry, so an adoption
// written into the wrong space can be undone at all.
func TestContractUnadopt(t *testing.T) {
	t.Parallel()

	const twoDeps = "schema: consumes/v1\nsystem: axon\ndependencies:\n" +
		"  - contract: XC-beta-content-feed\n    major: 1\n    since: \"2026-01-01\"\n" +
		"  - contract: XC-gamma-todo-feed\n    major: 4\n    since: \"2026-01-01\"\n"

	t.Run("removes only the named entry, through the funnel, in a space without the contract", func(t *testing.T) {
		t.Parallel()
		// No descriptor is seeded: the stray entry this verb exists for sits
		// in a space that does not hold the contract.
		mirrorDir := t.TempDir()
		writeMirrorFile(t, mirrorDir, "axon/consumes.yaml", twoDeps)
		fake := &fakeLifecycleFunnel{}
		cmd := cli.NewContractCommand(nil, fake, mirrorDir, "fixture-space", "axon", lifecycleManifest(), lifecycleHostConfig(), lifecycleActorResolver("agent", "bot"))

		io, out, errOut := newIO()
		if code := cmd.Run(context.Background(), []string{"unadopt", "XC-beta-content-feed", "--space", "fixture-space"}, io); code != 0 {
			t.Fatalf("code = %d, want 0; stdout=%s stderr=%s", code, out.String(), errOut.String())
		}
		if len(fake.calls) != 1 {
			t.Fatalf("expected exactly one funnel call, got %d", len(fake.calls))
		}
		call := fake.calls[0]
		if call.Verb != "contract-unadopt" {
			t.Fatalf("request kind = %q, want contract-unadopt", call.Verb)
		}
		if len(call.Files) != 1 || call.Files[0].Path != "axon/consumes.yaml" {
			t.Fatalf("expected one write to axon/consumes.yaml, got %+v", call.Files)
		}
		registry, err := space.ParseConsumes(call.Files[0].Content)
		if err != nil {
			t.Fatalf("ParseConsumes: %v", err)
		}
		if len(registry.Dependencies) != 1 || registry.Dependencies[0].Contract != "XC-gamma-todo-feed" {
			t.Fatalf("Dependencies = %+v, want only XC-gamma-todo-feed left", registry.Dependencies)
		}
	})

	t.Run("removing the last entry writes an empty, schema-shaped registry", func(t *testing.T) {
		t.Parallel()
		mirrorDir := t.TempDir()
		writeMirrorFile(t, mirrorDir, "axon/consumes.yaml",
			"schema: consumes/v1\nsystem: axon\ndependencies:\n  - contract: XC-beta-content-feed\n    major: 1\n    since: \"2026-01-01\"\n")
		fake := &fakeLifecycleFunnel{}
		cmd := cli.NewContractCommand(nil, fake, mirrorDir, "fixture-space", "axon", lifecycleManifest(), lifecycleHostConfig(), lifecycleActorResolver("agent", "bot"))

		io, _, errOut := newIO()
		if code := cmd.Run(context.Background(), []string{"unadopt", "XC-beta-content-feed"}, io); code != 0 {
			t.Fatalf("code = %d, want 0; stderr=%s", code, errOut.String())
		}
		if len(fake.calls) != 1 {
			t.Fatalf("expected exactly one funnel call, got %d", len(fake.calls))
		}
		content := string(fake.calls[0].Files[0].Content)
		if !strings.Contains(content, "dependencies: []") {
			t.Fatalf("an emptied registry must keep its `dependencies: []` key, got:\n%s", content)
		}
		if _, err := space.ParseConsumes(fake.calls[0].Files[0].Content); err != nil {
			t.Fatalf("ParseConsumes: %v", err)
		}
	})

	t.Run("an id the registry does not list is already not adopted, exit 0, no write", func(t *testing.T) {
		t.Parallel()
		mirrorDir := t.TempDir()
		writeMirrorFile(t, mirrorDir, "axon/consumes.yaml",
			"schema: consumes/v1\nsystem: axon\ndependencies:\n  - contract: XC-gamma-todo-feed\n    major: 4\n    since: \"2026-01-01\"\n")
		fake := &fakeLifecycleFunnel{}
		cmd := cli.NewContractCommand(nil, fake, mirrorDir, "fixture-space", "axon", lifecycleManifest(), lifecycleHostConfig(), lifecycleActorResolver("agent", "bot"))

		io, out, errOut := newIO()
		if code := cmd.Run(context.Background(), []string{"unadopt", "XC-beta-content-feed"}, io); code != 0 {
			t.Fatalf("code = %d, want 0; stderr=%s", code, errOut.String())
		}
		if len(fake.calls) != 0 {
			t.Fatalf("an absent entry must not open a PR, got %+v", fake.calls)
		}
		if !strings.Contains(out.String(), "already not adopted") {
			t.Fatalf("expected the idempotent message on stdout, got %q", out.String())
		}
	})

	t.Run("no consumes.yaml at all is already not adopted", func(t *testing.T) {
		t.Parallel()
		fake := &fakeLifecycleFunnel{}
		cmd := cli.NewContractCommand(nil, fake, t.TempDir(), "fixture-space", "axon", lifecycleManifest(), lifecycleHostConfig(), lifecycleActorResolver("agent", "bot"))

		io, out, errOut := newIO()
		if code := cmd.Run(context.Background(), []string{"unadopt", "XC-beta-content-feed"}, io); code != 0 {
			t.Fatalf("code = %d, want 0; stderr=%s", code, errOut.String())
		}
		if len(fake.calls) != 0 || !strings.Contains(out.String(), "already not adopted") {
			t.Fatalf("calls=%d stdout=%q, want no write and the idempotent message", len(fake.calls), out.String())
		}
	})

	t.Run("refuses a non-contract id", func(t *testing.T) {
		t.Parallel()
		fake := &fakeLifecycleFunnel{}
		cmd := cli.NewContractCommand(nil, fake, t.TempDir(), "fixture-space", "axon", lifecycleManifest(), lifecycleHostConfig(), lifecycleActorResolver("agent", "bot"))

		io, _, errOut := newIO()
		if code := cmd.Run(context.Background(), []string{"unadopt", "XQ-beta-20260726-x"}, io); code != 1 {
			t.Fatalf("code = %d, want 1; stderr=%s", code, errOut.String())
		}
		if !strings.Contains(errOut.String(), "not a contract id") || len(fake.calls) != 0 {
			t.Fatalf("stderr=%q calls=%d, want a not-a-contract refusal before any write", errOut.String(), len(fake.calls))
		}
	})

	t.Run("no id prints the usage line", func(t *testing.T) {
		t.Parallel()
		cmd := cli.NewContractCommand(nil, &fakeLifecycleFunnel{}, t.TempDir(), "fixture-space", "axon", lifecycleManifest(), lifecycleHostConfig(), lifecycleActorResolver("agent", "bot"))

		io, _, errOut := newIO()
		if code := cmd.Run(context.Background(), []string{"unadopt"}, io); code != 2 {
			t.Fatalf("code = %d, want 2", code)
		}
		if !strings.Contains(errOut.String(), "usage: a2a contract unadopt <XC-id> [--space <id>]") {
			t.Fatalf("expected the usage line, got %q", errOut.String())
		}
	})
}

// TestContractAdoptRefusesWithoutTheDescriptor is the other half of
// fb-20261204-a24f26: an explicit --major used to skip the descriptor read,
// so adopt wrote consumes.yaml in a space that does not hold the contract.
func TestContractAdoptRefusesWithoutTheDescriptor(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{
		{"adopt", "XC-beta-content-feed"},
		{"adopt", "XC-beta-content-feed", "--major", "2"},
		{"adopt", "XC-beta-content-feed", "--major", "2", "--space", "fixture-space"},
	} {
		t.Run(strings.Join(args[2:], " "), func(t *testing.T) {
			t.Parallel()
			fake := &fakeLifecycleFunnel{}
			cmd := cli.NewContractCommand(nil, fake, t.TempDir(), "fixture-space", "axon", lifecycleManifest(), lifecycleHostConfig(), lifecycleActorResolver("agent", "bot"))

			io, _, errOut := newIO()
			if code := cmd.Run(context.Background(), args, io); code != 1 {
				t.Fatalf("code = %d, want 1; stderr=%s", code, errOut.String())
			}
			if len(fake.calls) != 0 {
				t.Fatalf("a contract absent from the mirror must not reach the funnel, got %+v", fake.calls)
			}
			for _, want := range []string{`not in space "fixture-space"'s local mirror`, "--space <id>", "a2a sync"} {
				if !strings.Contains(errOut.String(), want) {
					t.Fatalf("stderr = %q, want it to contain %q", errOut.String(), want)
				}
			}
		})
	}
}

// TestContractMirrorPredicates pins the two exported predicates the wiring
// resolves an XC id's space with: a missing file is a negative, never an
// error (anti-pattern 22 is the other direction, checked by the wiring).
func TestContractMirrorPredicates(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeForeignContractDescriptor(t, dir, "beta", "content-feed", "1.0.0")
	writeMirrorFile(t, dir, "axon/consumes.yaml",
		"schema: consumes/v1\nsystem: axon\ndependencies:\n  - contract: XC-gamma-todo-feed\n    major: 4\n    since: \"2026-01-01\"\n")

	for _, tc := range []struct {
		name string
		got  func() (bool, error)
		want bool
	}{
		{"holds the published contract", func() (bool, error) { return cli.MirrorHoldsContract(dir, "XC-beta-content-feed") }, true},
		{"does not hold an unpublished one", func() (bool, error) { return cli.MirrorHoldsContract(dir, "XC-gamma-todo-feed") }, false},
		{"consumes lists the adopted id", func() (bool, error) { return cli.ConsumesListsContract(dir, "axon", "XC-gamma-todo-feed") }, true},
		{"consumes does not list another", func() (bool, error) { return cli.ConsumesListsContract(dir, "axon", "XC-beta-content-feed") }, false},
		{"no consumes.yaml lists nothing", func() (bool, error) { return cli.ConsumesListsContract(t.TempDir(), "axon", "XC-beta-content-feed") }, false},
	} {
		got, err := tc.got()
		if err != nil {
			t.Fatalf("%s: unexpected error %v", tc.name, err)
		}
		if got != tc.want {
			t.Fatalf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
	if _, err := cli.MirrorHoldsContract(dir, "not-an-id"); err == nil {
		t.Fatal("a malformed id must be an error, not a negative")
	}
}
