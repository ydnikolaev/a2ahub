// size: small
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ydnikolaev/a2ahub/internal/contractlag"
)

type fakeLagReader struct {
	report contractlag.Report
	err    error
	calls  int
}

func (f *fakeLagReader) ContractLag(context.Context) (contractlag.Report, error) {
	f.calls++
	return f.report, f.err
}

func lagTestReport() contractlag.Report {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	return contractlag.Judge(contractlag.Input{
		Complete: true,
		Pairings: []contractlag.Pairing{{
			Side: contractlag.SideProvider, Space: "sp1", Contract: "XC-axon-ingest", Consumer: "seomatrix", Provider: "axon",
			PinnedMajor: 1, LatestVersion: "2.0.0", LatestMajor: 2, AboveSince: now.Add(-40 * 24 * time.Hour), Grace: 30,
		}},
		Spaces: []contractlag.SpaceFact{{Space: "sp1", LastSync: now.Add(-time.Hour)}},
	}, now)
}

func lagTool(t *testing.T, reader ContractLagReader, degraded bool) HandlerFunc {
	t.Helper()
	registry := NewRegistry()
	registerContractTool(registry, NewDeps{}, ContractDeps{Lag: reader}, degraded)
	spec, ok := registry.Get("a2a_contract")
	if !ok {
		t.Fatal("a2a_contract is not registered")
	}
	return spec.Handler
}

// TestContractLagAction is a2a_contract action=lag: it is a listed action,
// it returns the cache read's report as it is (the verdict is the field a
// caller branches on), it is served on the degraded surface where the legacy
// writes are refused, and it refuses an argument it does not declare and a
// failed read.
func TestContractLagAction(t *testing.T) {
	t.Parallel()
	t.Run("listed beside the other actions", func(t *testing.T) {
		t.Parallel()
		if !slices.Contains(ContractActions, "lag") {
			t.Fatalf("ContractActions = %v, want lag in it", ContractActions)
		}
		registry := NewRegistry()
		registerContractTool(registry, NewDeps{}, ContractDeps{})
		spec, _ := registry.Get("a2a_contract")
		if !strings.Contains(spec.Description, "|lag|") {
			t.Fatalf("description %q does not name the lag action", spec.Description)
		}
	})

	t.Run("returns the report, on the degraded surface too", func(t *testing.T) {
		t.Parallel()
		for _, degraded := range []bool{false, true} {
			reader := &fakeLagReader{report: lagTestReport()}
			result, _, err := lagTool(t, reader, degraded)(context.Background(), json.RawMessage(`{"action":"lag"}`))
			if err != nil {
				t.Fatalf("degraded=%v: %v", degraded, err)
			}
			report, ok := result.(contractlag.Report)
			if !ok || report.Verdict != contractlag.VerdictObjections || len(report.Rows) != 1 || reader.calls != 1 {
				t.Fatalf("degraded=%v: result = %#v after %d call(s), want the objections report", degraded, result, reader.calls)
			}
		}
	})

	t.Run("an argument it does not declare is refused", func(t *testing.T) {
		t.Parallel()
		reader := &fakeLagReader{}
		_, _, err := lagTool(t, reader, false)(context.Background(), json.RawMessage(`{"action":"lag","space":"sp1"}`))
		if err == nil || !strings.Contains(err.Error(), "unknown field") || reader.calls != 0 {
			t.Fatalf("err = %v after %d call(s), want an unknown-field refusal before any read", err, reader.calls)
		}
	})

	t.Run("a failed read is an error, not an empty report", func(t *testing.T) {
		t.Parallel()
		_, _, err := lagTool(t, &fakeLagReader{err: errors.New("mirror unreadable")}, false)(context.Background(), json.RawMessage(`{"action":"lag"}`))
		if err == nil || !strings.Contains(err.Error(), "mirror unreadable") {
			t.Fatalf("err = %v, want the read's own error", err)
		}
	})
}
