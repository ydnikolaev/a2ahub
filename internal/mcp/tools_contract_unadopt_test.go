package mcp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/space"
)

func writeAxonConsumes(t *testing.T, mirrorDir, content string) {
	t.Helper()
	full := filepath.Join(mirrorDir, "axon", "consumes.yaml")
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
}

// TestContractUnadoptRemovesTheEntryInTheNamedSpace is the MCP half of
// fb-20261204-a24f26: unadopt names its space explicitly and removes only
// this system's own entry there, through that space's funnel, even though
// that space does not hold the contract.
func TestContractUnadoptRemovesTheEntryInTheNamedSpace(t *testing.T) {
	t.Parallel()
	deps, a, b := contractMultiSpaceDeps(t, "", "")
	writeAxonConsumes(t, a.mirrorDir, "schema: consumes/v1\nsystem: axon\ndependencies:\n"+
		"  - contract: XC-beta-content-feed\n    major: 1\n    since: \"2026-01-01\"\n"+
		"  - contract: XC-gamma-todo-feed\n    major: 4\n    since: \"2026-01-01\"\n")

	handler := newContractUnadoptHandler(deps)
	args, _ := json.Marshal(ContractUnadoptInput{Space: "space-a", ID: "XC-beta-content-feed"})
	if _, _, err := handler(context.Background(), args); err != nil {
		t.Fatalf("unadopt naming space-a failed: %v", err)
	}
	if len(a.funnel.calls) != 1 || len(b.funnel.calls) != 0 {
		t.Fatalf("calls: space-a=%d space-b=%d, want exactly one write in space-a", len(a.funnel.calls), len(b.funnel.calls))
	}
	call := a.funnel.calls[0]
	if call.Verb != "contract-unadopt" {
		t.Fatalf("verb = %q, want contract-unadopt", call.Verb)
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
}

// TestContractUnadoptIsIdempotent: an id the registry does not list, or no
// registry at all, is already_not_adopted with no write (AC-301.1).
func TestContractUnadoptIsIdempotent(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		consumes string
	}{
		{"not listed", "schema: consumes/v1\nsystem: axon\ndependencies:\n  - contract: XC-gamma-todo-feed\n    major: 4\n    since: \"2026-01-01\"\n"},
		{"no registry", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			deps, a, b := contractMultiSpaceDeps(t, "", "")
			if tc.consumes != "" {
				writeAxonConsumes(t, b.mirrorDir, tc.consumes)
			}
			handler := newContractUnadoptHandler(deps)
			args, _ := json.Marshal(ContractUnadoptInput{Space: "space-b", ID: "XC-beta-content-feed"})
			result, _, err := handler(context.Background(), args)
			if err != nil {
				t.Fatalf("unadopt: %v", err)
			}
			got, ok := result.(contractUnadoptResult)
			if !ok || !got.AlreadyNotAdopted || got.Space != "space-b" {
				t.Fatalf("result = %#v, want already_not_adopted in space-b", result)
			}
			if len(a.funnel.calls)+len(b.funnel.calls) != 0 {
				t.Fatalf("an absent entry must not write, got space-a=%d space-b=%d", len(a.funnel.calls), len(b.funnel.calls))
			}
		})
	}
}

// TestContractUnadoptRefusesWithoutSpaceWhenSeveralConnected: like the four
// legacy writes, unadopt never defaults to the space the handler was built
// against.
func TestContractUnadoptRefusesWithoutSpaceWhenSeveralConnected(t *testing.T) {
	t.Parallel()
	deps, a, _ := contractMultiSpaceDeps(t, "", "")
	writeAxonConsumes(t, a.mirrorDir, "schema: consumes/v1\nsystem: axon\ndependencies:\n  - contract: XC-beta-content-feed\n    major: 1\n    since: \"2026-01-01\"\n")

	handler := newContractUnadoptHandler(deps)
	args, _ := json.Marshal(ContractUnadoptInput{ID: "XC-beta-content-feed"})
	_, _, err := handler(context.Background(), args)
	if err == nil {
		t.Fatal("expected a refusal naming the connected spaces")
	}
	for _, want := range []string{"space-a", "space-b"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("err = %q, want it to name %q", err.Error(), want)
		}
	}
	if len(a.funnel.calls) != 0 {
		t.Fatalf("a refused call must not write, got %d", len(a.funnel.calls))
	}
}

// TestContractAdoptRefusesWithoutTheDescriptor: an explicit major no longer
// skips the descriptor read, so adopt cannot write consumes.yaml into a
// space that does not hold the contract (fb-20261204-a24f26).
func TestContractAdoptRefusesWithoutTheDescriptor(t *testing.T) {
	t.Parallel()
	deps, a, b := contractMultiSpaceDeps(t, "", "")
	writeContractDescriptorWithXOperational(t, b.mirrorDir, "beta", "content-feed", "1.0.0", "")

	handler := newContractAdoptHandler(deps)
	args, _ := json.Marshal(ContractAdoptInput{Space: "space-a", ID: "XC-beta-content-feed", Major: 1})
	_, _, err := handler(context.Background(), args)
	if err == nil {
		t.Fatal("adopt into a space without the descriptor succeeded")
	}
	for _, want := range []string{`not in space "space-a"'s local mirror`, "an explicit major does not skip this check"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("err = %q, want it to contain %q", err.Error(), want)
		}
	}
	if len(a.funnel.calls)+len(b.funnel.calls) != 0 {
		t.Fatalf("a refused adopt must not write, got space-a=%d space-b=%d", len(a.funnel.calls), len(b.funnel.calls))
	}
}
