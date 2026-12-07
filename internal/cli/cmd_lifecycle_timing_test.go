package cli_test

import (
	"context"
	"strings"
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/cli"
)

// The write verbs print a per-phase breakdown to stderr when asked (--timing),
// never to stdout, and hand the funnel a recorder so the funnel's own phases
// land in the same table. Asked or not, the verb's behaviour is unchanged.
func TestWriteVerbsTimingFlag(t *testing.T) {
	t.Parallel()

	type verb struct {
		name string
		// run builds the command over a fresh mirror and runs it with extra
		// appended to the verb's own arguments.
		run func(t *testing.T, fake *fakeLifecycleFunnel, extra []string) (code int, stdout, stderr string)
	}
	verbs := []verb{
		{"ack", func(t *testing.T, fake *fakeLifecycleFunnel, extra []string) (int, string, string) {
			mirrorDir := t.TempDir()
			id := "XQ-axon-20260721-t001"
			writeQuestionArtifact(t, mirrorDir, id, "beta")
			writeLifecycleEvent(t, mirrorDir, "axon", 0, id, "submit", "axon")
			cmd := cli.NewAckCommand(fake, mirrorDir, "fixture-space", "beta", lifecycleManifest(), lifecycleHostConfig(), lifecycleActorResolver("agent", "bot"))
			io, out, errOut := newIO()
			code := cmd.Run(context.Background(), append([]string{id}, extra...), io)
			return code, out.String(), errOut.String()
		}},
		{"note", func(t *testing.T, fake *fakeLifecycleFunnel, extra []string) (int, string, string) {
			mirrorDir := t.TempDir()
			id := "XQ-axon-20260721-t002"
			writeQuestionArtifact(t, mirrorDir, id, "beta")
			writeLifecycleEvent(t, mirrorDir, "axon", 0, id, "submit", "axon")
			cmd := cli.NewNoteCommand(fake, mirrorDir, "fixture-space", "beta", lifecycleManifest(), lifecycleHostConfig(), lifecycleActorResolver("agent", "bot"))
			io, out, errOut := newIO()
			code := cmd.Run(context.Background(), append([]string{id, "--note", "context"}, extra...), io)
			return code, out.String(), errOut.String()
		}},
		{"respond", func(t *testing.T, fake *fakeLifecycleFunnel, extra []string) (int, string, string) {
			mirrorDir := t.TempDir()
			id := "XQ-axon-20260721-t003"
			seedAcceptedQuestion(t, mirrorDir, id, "beta")
			cmd := cli.NewRespondCommand(fake, mirrorDir, "fixture-space", "beta", lifecycleManifest(), lifecycleHostConfig(), lifecycleActorResolver("agent", "bot"))
			io, out, errOut := newIO()
			code := cmd.Run(context.Background(), append([]string{id, "--result", "answered"}, extra...), io)
			return code, out.String(), errOut.String()
		}},
	}

	for _, v := range verbs {
		t.Run(v.name+"/asked", func(t *testing.T) {
			t.Parallel()
			fake := &fakeLifecycleFunnel{}
			code, stdout, stderr := v.run(t, fake, []string{"--timing"})
			if code != 0 {
				t.Fatalf("%s --timing: code = %d, want 0; stdout=%s stderr=%s", v.name, code, stdout, stderr)
			}
			if !strings.Contains(stderr, "  TOTAL ") {
				t.Errorf("%s --timing: stderr has no TOTAL row:\n%s", v.name, stderr)
			}
			if !strings.Contains(stderr, "  build-documents ") {
				t.Errorf("%s --timing: stderr has no build-documents row:\n%s", v.name, stderr)
			}
			if strings.Contains(stdout, "TOTAL") || strings.Contains(stdout, "build-documents") {
				t.Errorf("%s --timing: the breakdown leaked onto stdout:\n%s", v.name, stdout)
			}
			if len(fake.calls) != 1 {
				t.Fatalf("%s --timing: funnel calls = %d, want 1", v.name, len(fake.calls))
			}
			if fake.calls[0].Phases == nil {
				t.Errorf("%s --timing: SubmitRequest.Phases is nil, so the funnel could not report its own phases", v.name)
			}
		})
		t.Run(v.name+"/unasked", func(t *testing.T) {
			t.Parallel()
			fake := &fakeLifecycleFunnel{}
			code, stdout, stderr := v.run(t, fake, nil)
			if code != 0 {
				t.Fatalf("%s: code = %d, want 0; stdout=%s stderr=%s", v.name, code, stdout, stderr)
			}
			if strings.Contains(stderr, "TOTAL") {
				t.Errorf("%s: a fast run printed a breakdown nobody asked for:\n%s", v.name, stderr)
			}
		})
	}
}
