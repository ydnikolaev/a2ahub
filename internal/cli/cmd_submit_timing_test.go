package cli_test

import (
	"context"
	"strings"
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/cli"
)

// `submit --timing` prints the same per-phase table the lifecycle verbs do, to
// stderr, and passes the funnel a recorder; without the flag a fast submit is
// silent and carries no behavioural difference.
func TestSubmitTimingFlag(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		args       func(path string) []string
		wantReport bool
	}{
		{"asked", func(path string) []string { return []string{"--timing", path} }, true},
		{"asked after the positional", func(path string) []string { return []string{path, "--timing"} }, true},
		{"unasked", func(path string) []string { return []string{path} }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			stagingDir := t.TempDir()
			path := writeQuestionDraft(t, stagingDir, "XQ-axon-20260721-t9f9", "axon", "other")
			mirrorDir := t.TempDir()
			writeMinimalSpaceYAML(t, mirrorDir)
			legality := cli.NewLegalityAdapter(mirrorDir, "axon", testManifest())
			fake := &fakeSubmitFunnel{}
			cmd := cli.NewSubmitCommand(fake, legality, cli.NewNoopPendingMarker(), mirrorDir, "fixture-space", "axon", stagingDir, testHostConfig())

			io, out, errOut := newIO()
			code := cmd.Run(context.Background(), tc.args(path), io)
			if code != 0 {
				t.Fatalf("code = %d, want 0; stdout=%s stderr=%s", code, out.String(), errOut.String())
			}
			if len(fake.calls) != 1 {
				t.Fatalf("funnel calls = %d, want 1", len(fake.calls))
			}
			gotReport := strings.Contains(errOut.String(), "  TOTAL ")
			if gotReport != tc.wantReport {
				t.Errorf("breakdown on stderr = %v, want %v; stderr:\n%s", gotReport, tc.wantReport, errOut.String())
			}
			if strings.Contains(out.String(), "TOTAL") {
				t.Errorf("the breakdown leaked onto stdout:\n%s", out.String())
			}
			if tc.wantReport {
				for _, label := range []string{"  load ", "  build-request "} {
					if !strings.Contains(errOut.String(), label) {
						t.Errorf("stderr has no %q row:\n%s", strings.TrimSpace(label), errOut.String())
					}
				}
			}
			if fake.calls[0].Phases == nil {
				t.Errorf("SubmitRequest.Phases is nil, so the funnel could not report its own phases")
			}
		})
	}
}
