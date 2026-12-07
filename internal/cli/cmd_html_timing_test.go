package cli_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ydnikolaev/a2ahub/internal/cache"
	"github.com/ydnikolaev/a2ahub/internal/cli"
)

// `a2a html --timing` names where assemble spent its time: the "assemble" row
// stays in the table as the wall time of the call, and the stages it marks
// through the context-carried recorder print indented beneath it. Without
// --timing a fast render prints nothing, so the marks cost a reader nothing.
func TestHtmlCommand_TimingSplitsAssembleIntoStages(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		timing     bool
		wantReport bool
	}{
		{"asked", true, true},
		{"unasked", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			manifest := cliWriteManifest(t, dir, "axon", "seomatrix")
			base := time.Date(2026, 7, 1, 8, 0, 0, 0, time.UTC)
			cliWriteArtifact(t, dir, "seomatrix/exchanges/XW-seomatrix-20260701-a1.md", cliWR("XW-seomatrix-20260701-a1", "a1", "seomatrix", []string{"axon"}, "p1", false), "body")
			cliWriteEvent(t, dir, "seomatrix", "01HFX00000000000000000001", cliEvt("XW-seomatrix-20260701-a1", "submit", "seomatrix", base))
			store := cache.NewStore("axon", t.TempDir(), []cache.SpaceMirror{{SpaceID: "sp1", Dir: dir, RepoURL: dir, Manifest: manifest}}, func() time.Time { return base.Add(time.Hour) }, 0)

			args := []string{"--no-open", "--out", filepath.Join(t.TempDir(), "dash.html")}
			if tc.timing {
				args = append(args, "--timing")
			}
			io, _, errOut := newIO()
			if code := cli.NewHtmlCommand(store).Run(context.Background(), args, io); code != 0 {
				t.Fatalf("code = %d, stderr=%s", code, errOut.String())
			}
			got := errOut.String()
			if !tc.wantReport {
				// Without --timing the only output is the clock's own unasked
				// line for a render slower than slowPhaseThreshold (a loaded
				// host can get there); anything else is new noise.
				if got != "" && !strings.HasPrefix(got, "a2a html: this render took ") {
					t.Fatalf("a render without --timing printed %q", got)
				}
				return
			}
			lines := strings.Split(got, "\n")
			parent := -1
			for i, l := range lines {
				if strings.HasPrefix(l, "  assemble ") {
					parent = i
				}
			}
			if parent < 0 {
				t.Fatalf("no top-level assemble row:\n%s", got)
			}
			if strings.HasSuffix(lines[parent], "       0s") {
				t.Errorf("the assemble row reads as zero, so the stages swallowed it: %q", lines[parent])
			}
			for _, stage := range []string{"nodes", "dashboard-snapshot", "threads", "release-notes"} {
				found := false
				for _, l := range lines[parent+1:] {
					if strings.HasPrefix(l, "    "+stage+" ") {
						found = true
					}
				}
				if !found {
					t.Errorf("no indented %q stage beneath assemble:\n%s", stage, got)
				}
			}
		})
	}
}
