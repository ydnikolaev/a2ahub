package e2e

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/ydnikolaev/a2ahub/testkit/devkitspace"
)

// BenchmarkHtmlDevkitScale is the baseline `a2a html` is measured by
// (federation-2026-12 P4a): the built binary rendering the dashboard of a
// generated local space shaped like the live devkit space (16 participants,
// about 1000 exchange documents, about 2000 commits).
//
// Each iteration is one real `html --no-open --timing`; the rows the verb
// prints on stderr, including the stages indented beneath "assemble", are
// reported as `<phase>-ms` metrics. The first iteration rebuilds the cache
// projection, the rest read it.
//
//	go test ./internal/e2e -run '^$' -bench HtmlDevkitScale -benchtime 3x
func BenchmarkHtmlDevkitScale(b *testing.B) {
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
	out := filepath.Join(root, "dashboard.html")

	phaseTotals := map[string]time.Duration{}
	for b.Loop() {
		var stdout, stderr bytes.Buffer
		cmd := exec.Command(bin, "html", "--no-open", "--timing", "--out", out)
		cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = project, env, &stdout, &stderr
		if err := cmd.Run(); err != nil {
			b.Fatalf("a2a html: %v\nstdout: %s\nstderr: %s", err, stdout.String(), stderr.String())
		}
		for phase, spent := range parsePhaseReport(stderr.String()) {
			phaseTotals[phase] += spent
		}
	}
	for phase, spent := range phaseTotals {
		b.ReportMetric(float64(spent.Milliseconds())/float64(b.N), phase+"-ms")
	}
}
