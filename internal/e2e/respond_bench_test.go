package e2e

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ydnikolaev/a2ahub/testkit/devkitspace"
)

// BenchmarkRespondDevkitScale is the baseline `a2a respond` is measured by
// (federation-2026-12 P8, spec 08 section 2): the built binary answering one
// request on a generated local space shaped like the live devkit space
// (16 participants, about 1000 exchange documents, about 2000 commits).
//
// Each iteration is one real `respond --timing` against the same space, so the
// space grows by one response per iteration. The per-phase breakdown the verb
// prints on stderr is reported as extra metrics, one `<phase>-ms` per phase,
// beside the wall time of the whole process: the number to read is the one that
// names the phase, not the total.
//
//	go test ./internal/e2e -run '^$' -bench RespondDevkitScale -benchtime 3x
func BenchmarkRespondDevkitScale(b *testing.B) {
	root := b.TempDir()
	space := devkitspace.Build(b, root, devkitspace.DevkitScale())
	project, home := devkitspace.Connect(b, root, space)

	env := append(os.Environ(),
		"HOME="+home,
		"PATH="+binDir(b)+string(os.PathListSeparator)+os.Getenv("PATH"),
		"DEVKITSPACE_TOKEN=bench",
		"A2A_ACTOR_NAME=bench",
	)
	bin := filepath.Join(binDir(b), "a2a")

	phaseTotals := map[string]time.Duration{}
	for b.Loop() {
		var stdout, stderr bytes.Buffer
		cmd := exec.Command(bin, "respond", "--timing", "--result", "answered", space.RespondTarget)
		cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = project, env, &stdout, &stderr
		if err := cmd.Run(); err != nil {
			b.Fatalf("a2a respond: %v\nstdout: %s\nstderr: %s", err, stdout.String(), stderr.String())
		}
		for phase, spent := range parsePhaseReport(stderr.String()) {
			phaseTotals[phase] += spent
		}
	}
	for phase, spent := range phaseTotals {
		b.ReportMetric(float64(spent.Milliseconds())/float64(b.N), phase+"-ms")
	}
}

// parsePhaseReport reads the rows `--timing` prints ("  <label> <duration>")
// and returns each phase's duration. Lines that are not such a row (the verb's
// own output, a note) are skipped.
func parsePhaseReport(stderr string) map[string]time.Duration {
	phases := map[string]time.Duration{}
	for _, line := range strings.Split(stderr, "\n") {
		if !strings.HasPrefix(line, "  ") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		if d, err := time.ParseDuration(fields[1]); err == nil {
			phases[fields[0]] = d
		}
	}
	return phases
}
