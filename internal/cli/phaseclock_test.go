package cli

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/ydnikolaev/a2ahub/internal/cache"
	"github.com/ydnikolaev/a2ahub/internal/space"
)

// The write funnel and the cold cache rebuild take their recorder as a
// consumer-side interface and never import this package; the clock is what
// satisfies both.
var (
	_ space.PhaseRecorder = (*phaseClock)(nil)
	_ cache.PhaseRecorder = (*phaseClock)(nil)
)

// A fast render must stay quiet unless asked. A diagnostic that prints on
// every run is one people stop reading, and then the slow run's breakdown goes
// unread with the rest.
func TestPhaseClock_QuietWhenFastAndUnasked(t *testing.T) {
	t.Parallel()
	p := newPhaseClock("a2a html", "render")
	p.Mark("assemble")
	var buf bytes.Buffer
	p.report(&buf, false)
	if buf.Len() != 0 {
		t.Fatalf("a fast render printed a breakdown nobody asked for: %q", buf.String())
	}
}

func TestPhaseClock_PrintsWhenAsked(t *testing.T) {
	t.Parallel()
	p := newPhaseClock("a2a html", "render")
	p.Mark("assemble")
	p.Mark("render")
	var buf bytes.Buffer
	p.report(&buf, true)
	got := buf.String()
	for _, want := range []string{"assemble", "render", "TOTAL"} {
		if !strings.Contains(got, want) {
			t.Fatalf("--timing output is missing %q:\n%s", want, got)
		}
	}
}

// THE POINT OF THE WHOLE FILE: a render slow enough to notice explains itself
// without anyone remembering a flag. `a2a html` was reported at about a minute
// and diagnosed by guessing, because there was nothing to read.
func TestPhaseClock_SlowRenderExplainsItselfUnasked(t *testing.T) {
	t.Parallel()
	p := newPhaseClock("a2a html", "render")
	p.start = p.start.Add(-2 * slowPhaseThreshold)
	p.last = p.start
	p.Mark("assemble")

	var buf bytes.Buffer
	p.report(&buf, false)
	got := buf.String()
	if !strings.Contains(got, "printed unasked because it was slow") {
		t.Fatalf("a slow render must explain itself without --timing:\n%s", got)
	}
	if !strings.Contains(got, "assemble") {
		t.Fatalf("the unasked breakdown must still name the phases:\n%s", got)
	}
}

// The phases are ordered by cost, because the first line is the answer to
// "what is slow" and a reader should not have to scan for it.
func TestPhaseClock_SlowestFirst(t *testing.T) {
	t.Parallel()
	p := newPhaseClock("a2a html", "render")
	p.spent = map[string]time.Duration{"assemble": time.Millisecond, "render": time.Second}
	p.order = []string{"assemble", "render"}

	var buf bytes.Buffer
	p.report(&buf, true)
	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) < 2 || !strings.Contains(lines[0], "render") {
		t.Fatalf("the most expensive phase must come first:\n%s", buf.String())
	}
}

// `a2a html --timing` was a shipped surface before the clock became shared, so
// its bytes are pinned: the rows, their order, their column and the unasked
// line must read exactly as they did.
func TestPhaseClock_HTMLReportBytesUnchanged(t *testing.T) {
	t.Parallel()
	p := newPhaseClock("a2a html", "render")
	p.start = p.start.Add(-2 * slowPhaseThreshold)
	p.spent = map[string]time.Duration{"snapshot": 4 * time.Millisecond, "render": 1500 * time.Millisecond, "write": 12 * time.Millisecond}
	p.order = []string{"snapshot", "render", "write"}

	var buf bytes.Buffer
	p.report(&buf, false)
	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != 5 {
		t.Fatalf("want the unasked line, 3 phases and TOTAL (5 lines), got %d:\n%s", len(lines), buf.String())
	}
	if !strings.HasPrefix(lines[0], "a2a html: this render took 6") ||
		!strings.HasSuffix(lines[0], " — the breakdown below is printed unasked because it was slow.") {
		t.Fatalf("unasked line changed: %q", lines[0])
	}
	want := []string{
		"  render         1.5s",
		"  write          12ms",
		"  snapshot        4ms",
	}
	for i, w := range want {
		if lines[1+i] != w {
			t.Errorf("row %d = %q, want %q", i, lines[1+i], w)
		}
	}
	if !strings.HasPrefix(lines[4], "  TOTAL ") {
		t.Errorf("last row = %q, want the TOTAL row", lines[4])
	}
}

// The clock is shared, so the unasked line has to name WHICH run was slow: a
// write verb must not claim a render.
func TestPhaseClock_UnaskedLineNamesTheVerbAndNoun(t *testing.T) {
	t.Parallel()
	p := newPhaseClock("respond", "write")
	p.start = p.start.Add(-2 * slowPhaseThreshold)
	p.last = p.start
	p.Mark("open-pr")

	var buf bytes.Buffer
	p.report(&buf, false)
	if !strings.HasPrefix(buf.String(), "respond: this write took ") {
		t.Fatalf("a slow write must say so, got:\n%s", buf.String())
	}
}

// A write phase is named longer than a render phase ("validate-candidate" is 18
// characters); the column widens for it instead of running into the duration.
func TestPhaseClock_WidensTheColumnForALongLabel(t *testing.T) {
	t.Parallel()
	p := newPhaseClock("respond", "write")
	p.spent = map[string]time.Duration{"validate-candidate": time.Second}
	p.order = []string{"validate-candidate"}

	var buf bytes.Buffer
	p.report(&buf, true)
	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if lines[0] != "  validate-candidate       1s" {
		t.Fatalf("row = %q", lines[0])
	}
	if !strings.HasPrefix(lines[1], "  TOTAL              ") {
		t.Fatalf("TOTAL must share the widened column, got %q", lines[1])
	}
}

// A caller that was not asked to time passes no clock; the funnel and the
// cache call Mark unconditionally, and a nil clock must cost nothing and print
// nothing.
func TestPhaseClock_NilClockIsInert(t *testing.T) {
	t.Parallel()
	var p *phaseClock
	p.Mark("anything")
	var buf bytes.Buffer
	p.report(&buf, true)
	if buf.Len() != 0 {
		t.Fatalf("a nil clock printed %q", buf.String())
	}
}

// Record puts work done before the clock started into the table and into the
// total, so the rows still add up to what the person waited for.
func TestPhaseClock_RecordAddsAPhaseThatEndedBeforeTheClockStarted(t *testing.T) {
	t.Parallel()
	p := newPhaseClock("a2a inbox", "read")
	p.Record("sync", 2*time.Second)
	p.Record("ignored", 0)
	p.Record("ignored-too", -time.Second)

	var buf bytes.Buffer
	p.report(&buf, true)
	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "  sync ") || !strings.HasSuffix(lines[0], "      2s") {
		t.Fatalf("want one sync row of 2s then TOTAL, got:\n%s", buf.String())
	}
	// TOTAL is the recorded 2s plus the real time since the clock started, which
	// a loaded machine stretches past a millisecond ("2.001s"), so it is read as a
	// duration and bounded rather than compared as text.
	fields := strings.Fields(lines[1])
	if len(fields) != 2 || fields[0] != "TOTAL" {
		t.Fatalf("want a TOTAL row, got %q", lines[1])
	}
	total, err := time.ParseDuration(fields[1])
	if err != nil || total < 2*time.Second || total >= 3*time.Second {
		t.Fatalf("TOTAL must include the recorded 2s, got %q", lines[1])
	}
}

// A group keeps its place in the table with its wall time, and the stages
// marked while it was open print beneath it. `a2a html --timing` was one 8-14 s
// "assemble" row nobody could take apart; the stages must explain it without
// making the parent row read as zero, because the before/after comparison is of
// that row.
func TestPhaseClock_GroupRowIsWallTimeAndStagesPrintBeneathIt(t *testing.T) {
	t.Parallel()
	p := newPhaseClock("a2a html", "render")
	p.Mark("snapshot")
	p.Enter("assemble")
	p.last = p.last.Add(-300 * time.Millisecond)
	p.Mark("nodes")
	p.last = p.last.Add(-700 * time.Millisecond)
	p.Mark("threads")
	p.last = p.last.Add(-100 * time.Millisecond)
	p.Mark("assemble")
	p.last = p.last.Add(-50 * time.Millisecond)
	p.Mark("render")

	var buf bytes.Buffer
	p.report(&buf, true)
	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != 6 {
		t.Fatalf("want assemble, its two stages, render, snapshot, TOTAL (6 lines), got %d:\n%s", len(lines), buf.String())
	}
	if !strings.HasPrefix(lines[0], "  assemble ") || !strings.HasSuffix(lines[0], "1.1s") {
		t.Errorf("row 0 = %q, want the assemble row at its 1.1s wall time", lines[0])
	}
	if !strings.HasPrefix(lines[1], "    threads ") || !strings.HasSuffix(lines[1], "700ms") {
		t.Errorf("row 1 = %q, want the slowest stage, indented, 700ms", lines[1])
	}
	if !strings.HasPrefix(lines[2], "    nodes ") || !strings.HasSuffix(lines[2], "300ms") {
		t.Errorf("row 2 = %q, want the next stage, indented, 300ms", lines[2])
	}
}

// A mark made after the group closed is an ordinary row again.
func TestPhaseClock_MarkAfterTheGroupClosesIsNotItsStage(t *testing.T) {
	t.Parallel()
	p := newPhaseClock("a2a html", "render")
	p.Enter("assemble")
	p.Mark("assemble")
	p.Mark("render")
	if len(p.kids["assemble"]) != 0 {
		t.Fatalf("render was marked after the group closed but is its stage: %v", p.kids["assemble"])
	}
}

func TestPhaseClock_NilClockIgnoresEnter(t *testing.T) {
	t.Parallel()
	var p *phaseClock
	p.Enter("assemble")
}
