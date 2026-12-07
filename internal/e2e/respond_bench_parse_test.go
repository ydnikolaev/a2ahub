package e2e

import (
	"testing"
	"time"
)

// The benchmark reports what `--timing` printed, so the parse of those rows is
// what the reported numbers rest on: a misread row is a wrong number in a
// measurement nobody re-derives.
func TestParsePhaseReport(t *testing.T) {
	t.Parallel()

	stderr := "respond: this write took 23.6s — the breakdown below is printed unasked because it was slow.\n" +
		"  open-pr                 22s\n" +
		"  validate-final        523ms\n" +
		"  load-parent              0s\n" +
		"  TOTAL               23.571s\n" +
		"note: a line that is not a phase row\n" +
		"  two words here\n"

	got := parsePhaseReport(stderr)
	want := map[string]time.Duration{
		"open-pr":        22 * time.Second,
		"validate-final": 523 * time.Millisecond,
		"load-parent":    0,
		"TOTAL":          23*time.Second + 571*time.Millisecond,
	}
	if len(got) != len(want) {
		t.Fatalf("parsed %d rows %v, want %d rows %v", len(got), got, len(want), want)
	}
	for label, d := range want {
		if got[label] != d {
			t.Errorf("%s = %v, want %v", label, got[label], d)
		}
	}
}
