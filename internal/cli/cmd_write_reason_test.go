// size: small
package cli_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/cli"
)

// TestFailedWriteWithTimingTableEndsStderrWithTheReason: a reader takes the last
// line of a failed command for what went wrong, so the phase table comes first.
func TestFailedWriteWithTimingTableEndsStderrWithTheReason(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		verb string
		run  func(t *testing.T, stdio cli.IO) int
		want string
	}{
		{
			verb: "submit",
			run: func(t *testing.T, stdio cli.IO) int {
				mirrorDir, stagingDir := canonicalTempDir(t), canonicalTempDir(t)
				writeMinimalSpaceYAML(t, mirrorDir)
				path := writeQuestionDraft(t, stagingDir, "XQ-axon-20260721-k3f9", "axon", "other")
				failing := &fakeSubmitFunnel{err: errors.New("the host said no")}
				legality := cli.NewLegalityAdapter(mirrorDir, "axon", testManifest())
				cmd := cli.NewSubmitCommand(failing, legality, cli.NewNoopPendingMarker(), mirrorDir, "fixture-space", "axon", stagingDir, testHostConfig())
				return cmd.Run(context.Background(), []string{path, "--timing"}, stdio)
			},
			want: "submit: the host said no",
		},
		{
			verb: "accept",
			run: func(t *testing.T, stdio cli.IO) int {
				cmd := cli.NewAcceptCommand(nil, canonicalTempDir(t), "fixture-space", "beta", lifecycleManifest(), lifecycleHostConfig(), lifecycleActorResolver("agent", "bot"))
				return cmd.Run(context.Background(), []string{"XQ-axon-20260721-none", "--timing"}, stdio)
			},
			want: "accept: XQ-axon-20260721-none: ",
		},
	} {
		t.Run(tc.verb, func(t *testing.T) {
			t.Parallel()
			stdio, _, errOut := newIO()
			if code := tc.run(t, stdio); code != 1 {
				t.Fatalf("code = %d, want 1; stderr=%s", code, errOut.String())
			}
			lines := strings.Split(strings.TrimRight(errOut.String(), "\n"), "\n")
			if !strings.Contains(errOut.String(), "TOTAL") {
				t.Fatalf("no timing table on stderr: %q", errOut.String())
			}
			if last := lines[len(lines)-1]; !strings.HasPrefix(last, tc.want) {
				t.Errorf("last stderr line = %q, want it to start with %q", last, tc.want)
			}
		})
	}
}
