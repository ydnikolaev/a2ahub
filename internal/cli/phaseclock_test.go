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

// drivenClock is the time source every test here hands the phase clock: it
// moves only when a test advances it, so a row is exactly what the test said
// and never the milliseconds a loaded host spent between two calls.
type drivenClock struct{ at time.Time }

func (c *drivenClock) now() time.Time { return c.at }

func (c *drivenClock) advance(d time.Duration) { c.at = c.at.Add(d) }

// newDrivenPhaseClock starts a phase clock on a driven time source.
func newDrivenPhaseClock(verb, noun string) (*phaseClock, *drivenClock) {
	src := &drivenClock{at: time.Date(2026, time.December, 13, 12, 0, 0, 0, time.UTC)}
	return newPhaseClockFrom(verb, noun, src.now), src
}

func reportLines(p *phaseClock, requested bool) []string {
	var buf bytes.Buffer
	p.report(&buf, requested)
	return strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
}

// A fast render must stay quiet unless asked. A diagnostic that prints on
// every run is one people stop reading, and then the slow run's breakdown goes
// unread with the rest.
func TestPhaseClock_QuietWhenFastAndUnasked(t *testing.T) {
	t.Parallel()
	p, src := newDrivenPhaseClock("a2a html", "render")
	src.advance(slowPhaseThreshold - time.Nanosecond)
	p.Mark("assemble")
	var buf bytes.Buffer
	p.report(&buf, false)
	if buf.Len() != 0 {
		t.Fatalf("a fast render printed a breakdown nobody asked for: %q", buf.String())
	}
}

func TestPhaseClock_PrintsWhenAsked(t *testing.T) {
	t.Parallel()
	p, src := newDrivenPhaseClock("a2a html", "render")
	src.advance(40 * time.Millisecond)
	p.Mark("assemble")
	src.advance(10 * time.Millisecond)
	p.Mark("render")
	want := []string{
		"  assemble       40ms",
		"  render         10ms",
		"  TOTAL          50ms",
	}
	got := reportLines(p, true)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("--timing output =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// THE POINT OF THE WHOLE FILE: a render slow enough to notice explains itself
// without anyone remembering a flag. `a2a html` was reported at about a minute
// and diagnosed by guessing, because there was nothing to read.
func TestPhaseClock_SlowRenderExplainsItselfUnasked(t *testing.T) {
	t.Parallel()
	p, src := newDrivenPhaseClock("a2a html", "render")
	src.advance(2 * slowPhaseThreshold)
	p.Mark("assemble")

	got := reportLines(p, false)
	want := []string{
		"a2a html: this render took 6s — the breakdown below is printed unasked because it was slow.",
		"  assemble         6s",
		"  TOTAL            6s",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("a slow render must explain itself without --timing:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// The threshold is inclusive: a run of exactly slowPhaseThreshold is slow.
func TestPhaseClock_ThresholdItselfIsSlow(t *testing.T) {
	t.Parallel()
	p, src := newDrivenPhaseClock("a2a html", "render")
	src.advance(slowPhaseThreshold)
	p.Mark("assemble")
	var buf bytes.Buffer
	p.report(&buf, false)
	if !strings.Contains(buf.String(), "printed unasked because it was slow") {
		t.Fatalf("a run of exactly the threshold must explain itself:\n%s", buf.String())
	}
}

// The phases are ordered by cost, because the first line is the answer to
// "what is slow" and a reader should not have to scan for it.
func TestPhaseClock_SlowestFirst(t *testing.T) {
	t.Parallel()
	p, _ := newDrivenPhaseClock("a2a html", "render")
	p.spent = map[string]time.Duration{"assemble": time.Millisecond, "render": time.Second}
	p.order = []string{"assemble", "render"}

	lines := reportLines(p, true)
	if len(lines) < 2 || !strings.Contains(lines[0], "render") {
		t.Fatalf("the most expensive phase must come first:\n%s", strings.Join(lines, "\n"))
	}
}

// `a2a html --timing` was a shipped surface before the clock became shared, so
// its bytes are pinned: the rows, their order, their column and the unasked
// line must read exactly as they did.
func TestPhaseClock_HTMLReportBytesUnchanged(t *testing.T) {
	t.Parallel()
	p, src := newDrivenPhaseClock("a2a html", "render")
	src.advance(2 * slowPhaseThreshold)
	p.spent = map[string]time.Duration{"snapshot": 4 * time.Millisecond, "render": 1500 * time.Millisecond, "write": 12 * time.Millisecond}
	p.order = []string{"snapshot", "render", "write"}

	got := reportLines(p, false)
	want := []string{
		"a2a html: this render took 6s — the breakdown below is printed unasked because it was slow.",
		"  render         1.5s",
		"  write          12ms",
		"  snapshot        4ms",
		"  TOTAL            6s",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("report bytes changed:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// The clock is shared, so the unasked line has to name WHICH run was slow: a
// write verb must not claim a render.
func TestPhaseClock_UnaskedLineNamesTheVerbAndNoun(t *testing.T) {
	t.Parallel()
	p, src := newDrivenPhaseClock("respond", "write")
	src.advance(2 * slowPhaseThreshold)
	p.Mark("open-pr")

	got := reportLines(p, false)
	if got[0] != "respond: this write took 6s — the breakdown below is printed unasked because it was slow." {
		t.Fatalf("a slow write must say so, got:\n%s", strings.Join(got, "\n"))
	}
}

// A write phase is named longer than a render phase ("validate-candidate" is 18
// characters); the column widens for it instead of running into the duration.
func TestPhaseClock_WidensTheColumnForALongLabel(t *testing.T) {
	t.Parallel()
	p, _ := newDrivenPhaseClock("respond", "write")
	p.spent = map[string]time.Duration{"validate-candidate": time.Second}
	p.order = []string{"validate-candidate"}

	lines := reportLines(p, true)
	if lines[0] != "  validate-candidate       1s" {
		t.Fatalf("row = %q", lines[0])
	}
	if lines[1] != "  TOTAL                    0s" {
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
	p, _ := newDrivenPhaseClock("a2a inbox", "read")
	p.Record("sync", 2*time.Second)
	p.Record("ignored", 0)
	p.Record("ignored-too", -time.Second)

	got := reportLines(p, true)
	want := []string{
		"  sync             2s",
		"  TOTAL            2s",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("want one sync row of 2s then TOTAL of 2s, got:\n%s", strings.Join(got, "\n"))
	}
}

// A group keeps its place in the table with its wall time, and the stages
// marked while it was open print beneath it. `a2a html --timing` was one 8-14 s
// "assemble" row nobody could take apart; the stages must explain it without
// making the parent row read as zero, because the before/after comparison is of
// that row.
func TestPhaseClock_GroupRowIsWallTimeAndStagesPrintBeneathIt(t *testing.T) {
	t.Parallel()
	p, src := newDrivenPhaseClock("a2a html", "render")
	p.Mark("snapshot")
	p.Enter("assemble")
	src.advance(300 * time.Millisecond)
	p.Mark("nodes")
	src.advance(700 * time.Millisecond)
	p.Mark("threads")
	src.advance(100 * time.Millisecond)
	p.Mark("assemble")
	src.advance(50 * time.Millisecond)
	p.Mark("render")

	got := reportLines(p, true)
	want := []string{
		"  assemble       1.1s",
		"    threads     700ms",
		"    nodes       300ms",
		"  render         50ms",
		"  snapshot         0s",
		"  TOTAL         1.15s",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("group report =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// A mark made after the group closed is an ordinary row again.
func TestPhaseClock_MarkAfterTheGroupClosesIsNotItsStage(t *testing.T) {
	t.Parallel()
	p, _ := newDrivenPhaseClock("a2a html", "render")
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
