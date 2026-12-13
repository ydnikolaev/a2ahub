// size: small
package cli_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ydnikolaev/a2ahub/internal/cli"
	"github.com/ydnikolaev/a2ahub/internal/contractlag"
)

var contractLagNow = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

// fakeContractLag is the cache read's seam: a fixed report, or an error.
type fakeContractLag struct {
	report contractlag.Report
	err    error
}

func (f fakeContractLag) ContractLag(context.Context) (contractlag.Report, error) {
	return f.report, f.err
}

// lagReport judges one input through the real judge, so the fake's verdict is
// the production verdict and not a number this test chose.
func lagReport(complete bool, spaces []contractlag.SpaceFact, grace any, publishedDaysAgo int) contractlag.Report {
	in := contractlag.Input{Complete: complete, Spaces: spaces}
	if grace != nil || publishedDaysAgo >= 0 {
		pairing := contractlag.Pairing{
			Side: contractlag.SideConsumer, Space: "sp1", Contract: "XC-axon-ingest", Consumer: "seomatrix", Provider: "axon",
			PinnedMajor: 1, LatestVersion: "2.0.0", LatestMajor: 2, Grace: grace,
		}
		if publishedDaysAgo >= 0 {
			pairing.AboveSince = contractLagNow.Add(-time.Duration(publishedDaysAgo) * 24 * time.Hour)
		}
		in.Pairings = []contractlag.Pairing{pairing}
	}
	return contractlag.Judge(in, contractLagNow)
}

func runContractLag(t *testing.T, reader cli.ContractLagReader, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	io, out, errOut := newIO()
	code = cli.NewContractLagCommand(reader).Run(context.Background(), args, io)
	return code, out.String(), errOut.String()
}

// TestContractLagExitCodes is the verdict reaching the process boundary: clean
// 0, a pairing past its grace 1, usage 2, a read that did not measure
// everything 3, and a past pairing still 1 over an incomplete read.
func TestContractLagExitCodes(t *testing.T) {
	t.Parallel()
	const none = -1
	for _, tc := range []struct {
		name   string
		reader fakeContractLag
		args   []string
		want   int
	}{
		{"no pairing lags", fakeContractLag{report: lagReport(true, nil, nil, none)}, nil, 0},
		{"within the grace", fakeContractLag{report: lagReport(true, nil, 30, 5)}, nil, 0},
		{"no grace declared is not past", fakeContractLag{report: lagReport(true, nil, nil, 400)}, nil, 0},
		{"past the grace", fakeContractLag{report: lagReport(true, nil, 30, 31)}, nil, 1},
		{"past the grace, read incomplete", fakeContractLag{report: lagReport(false, nil, 30, 31)}, nil, 1},
		{"a read that did not see every registry", fakeContractLag{report: lagReport(false, nil, nil, none)}, nil, 3},
		{"a grace that cannot be judged", fakeContractLag{report: lagReport(true, nil, "thirty", 31)}, nil, 3},
		{"a read that failed outright", fakeContractLag{err: errors.New("mirror unreadable")}, nil, 3},
		{"an unexpected positional", fakeContractLag{report: lagReport(true, nil, nil, none)}, []string{"XC-axon-ingest"}, 2},
		{"an unknown flag", fakeContractLag{report: lagReport(true, nil, nil, none)}, []string{"--nope"}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			code, _, _ := runContractLag(t, tc.reader, tc.args...)
			if code != tc.want {
				t.Fatalf("exit = %d, want %d", code, tc.want)
			}
		})
	}
}

// TestContractLagStatesMirrorSync is REQ-7 at the surface: the output says it
// was read from the local mirror and when each space last synced, in the human
// text and in --json, and a never-synced space is null, not a made-up time.
func TestContractLagStatesMirrorSync(t *testing.T) {
	t.Parallel()
	spaces := []contractlag.SpaceFact{
		{Space: "sp1", LastSync: contractLagNow.Add(-26 * time.Hour), Stale: true},
		{Space: "sp2"},
	}
	reader := fakeContractLag{report: lagReport(true, spaces, 30, 31)}

	t.Run("human text", func(t *testing.T) {
		t.Parallel()
		_, out, _ := runContractLag(t, reader)
		for _, want := range []string{
			"read from the local mirror (source: local-mirror)",
			"space sp1: last sync 2026-12-12T10:00:00Z (26h ago), stale: run `a2a sync`",
			"space sp2: never synced",
			"as consumer:",
			"XC-axon-ingest",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("output lacks %q:\n%s", want, out)
			}
		}
	})

	t.Run("json", func(t *testing.T) {
		t.Parallel()
		_, out, _ := runContractLag(t, reader, "--json")
		var got struct {
			Source  string `json:"source"`
			Verdict string `json:"verdict"`
			Spaces  []struct {
				Name     string  `json:"name"`
				LastSync *string `json:"last_sync"`
				Stale    bool    `json:"stale"`
			} `json:"spaces"`
		}
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("--json is not JSON: %v\n%s", err, out)
		}
		if got.Source != "local-mirror" || got.Verdict != contractlag.VerdictObjections || len(got.Spaces) != 2 {
			t.Fatalf("report = %+v", got)
		}
		if got.Spaces[0].LastSync == nil || *got.Spaces[0].LastSync != "2026-12-12T10:00:00Z" || !got.Spaces[0].Stale {
			t.Fatalf("sp1 = %+v, want the last sync and stale", got.Spaces[0])
		}
		if got.Spaces[1].LastSync != nil {
			t.Fatalf("sp2 last_sync = %q, want null for a never-synced space", *got.Spaces[1].LastSync)
		}
	})
}
