// size: small
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ydnikolaev/a2ahub/internal/cli"
	"github.com/ydnikolaev/a2ahub/internal/contractlag"
	"github.com/ydnikolaev/a2ahub/internal/mcp"
)

// oneReport satisfies both surfaces' reader seams: the CLI verb and the MCP
// handler each take "the cache read that returns a report", and in production
// both are handed the same *cache.Store.
type oneReport struct{ report contractlag.Report }

func (o oneReport) ContractLag(context.Context) (contractlag.Report, error) { return o.report, nil }

// TestContractLagSameRowsBothSurfaces holds REQ-6: one report, read through
// `a2a contract lag --json` and through a2a_contract action=lag, is the same
// bytes, so an agent and a person never see different rows for one mirror.
func TestContractLagSameRowsBothSurfaces(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	report := contractlag.Judge(contractlag.Input{
		Complete: true,
		Pairings: []contractlag.Pairing{
			{Side: contractlag.SideConsumer, Space: "sp1", Contract: "XC-axon-ingest", Consumer: "seomatrix", Provider: "axon",
				PinnedMajor: 1, LatestVersion: "2.0.0", LatestMajor: 2, AboveSince: now.Add(-40 * 24 * time.Hour), Grace: 30},
			{Side: contractlag.SideProvider, Space: "sp1", Contract: "XC-seomatrix-feed", Consumer: "axon", Provider: "seomatrix",
				PinnedMajor: 2, LatestVersion: "3.0.0", LatestMajor: 3, AboveSince: now.Add(-2 * 24 * time.Hour), Grace: 30},
			{Side: contractlag.SideConsumer, Space: "sp1", Contract: "XC-axon-legacy", Consumer: "seomatrix", Provider: "axon",
				PinnedMajor: 1, LatestVersion: "2.0.0", LatestMajor: 2, AboveSince: now.Add(-9 * 24 * time.Hour)},
		},
		Spaces: []contractlag.SpaceFact{{Space: "sp1", LastSync: now.Add(-time.Hour)}, {Space: "sp2"}},
	}, now)
	reader := oneReport{report: report}

	var cliOut, cliErr bytes.Buffer
	code := cli.NewContractLagCommand(reader).Run(context.Background(), []string{"--json"}, cli.IO{Stdin: strings.NewReader(""), Stdout: &cliOut, Stderr: &cliErr})
	if code != 1 {
		t.Fatalf("CLI exit = %d, want 1 (a past pairing); stderr=%s", code, cliErr.String())
	}

	result, _, err := mcp.NewContractLagHandler(reader)(context.Background(), json.RawMessage(`{"action":"lag"}`))
	if err != nil {
		t.Fatalf("MCP handler: %v", err)
	}
	mcpJSON, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("encode the MCP result: %v", err)
	}
	if got, want := strings.TrimSpace(cliOut.String()), string(mcpJSON); got != want {
		t.Fatalf("the two surfaces answered differently:\nCLI: %s\nMCP: %s", got, want)
	}
	if len(report.Rows) != 3 || report.Past != 1 {
		t.Fatalf("the shared world is wrong: %+v", report)
	}
}
