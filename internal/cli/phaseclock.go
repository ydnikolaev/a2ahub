package cli

import (
	"fmt"
	"io"
	"sort"
	"time"
)

// slowPhaseThreshold is when a run stops being something a person waits
// through and becomes something they complain about. Below it the breakdown is
// noise; at or above it, the breakdown is the first thing anyone would ask for,
// so it is printed WITHOUT being asked.
const slowPhaseThreshold = 3 * time.Second

// phaseLabelWidth is the narrowest label column. A longer label widens the
// column for that report, so the rows stay aligned without clipping a name.
const phaseLabelWidth = 10

// phaseClock records how long each stage of a run took.
//
// It exists because the alternative is guessing. `a2a html` was reported as
// taking about a minute; the natural suspect was the release-notes corpus
// carried on the versions page, and measuring it took that suspect off the
// table in one command — 8.7 ms to load all 46 releases, inside an 80 ms
// end-to-end demo render. Without a breakdown the next report would have been
// diagnosed by the next plausible story.
//
// One clock serves `a2a html` (verb "a2a html", noun "render") and the write
// verbs (verb "respond", noun "write"): the same discipline, one home. Its Mark
// method is the whole of what the write funnel and the cold cache rebuild need
// from it, so they take it as a consumer-side recorder and never import this
// package.
type phaseClock struct {
	verb  string
	noun  string
	start time.Time
	last  time.Time
	order []string
	spent map[string]time.Duration
}

// newPhaseClock starts a clock. verb prefixes the unasked line and noun names
// what was slow in it ("a2a html: this render took ...").
func newPhaseClock(verb, noun string) *phaseClock {
	now := time.Now()
	return &phaseClock{verb: verb, noun: noun, start: now, last: now, spent: map[string]time.Duration{}}
}

// Mark closes the phase named by label. Phases are measured as the gap since
// the previous mark, so a caller adds one line per stage and nothing has to
// stay in step with anything else. A nil clock records nothing, so a caller
// that was not asked to time does not have to guard each call.
func (p *phaseClock) Mark(label string) {
	if p == nil {
		return
	}
	now := time.Now()
	if _, seen := p.spent[label]; !seen {
		p.order = append(p.order, label)
	}
	p.spent[label] += now.Sub(p.last)
	p.last = now
}

// Record adds a phase that already happened, took d, and ended before this
// clock started: work the transport did before it handed control to the verb
// (a mirror refresh). The run's total grows by d, so the table still adds up.
// A zero or negative d records nothing.
func (p *phaseClock) Record(label string, d time.Duration) {
	if p == nil || d <= 0 {
		return
	}
	if _, seen := p.spent[label]; !seen {
		p.order = append(p.order, label)
	}
	p.spent[label] += d
	p.start = p.start.Add(-d)
}

// report writes the breakdown to w when asked, or unasked when the run was
// slow enough to notice. It goes to STDERR: this is a diagnostic about the
// run, not part of the artifact, and `--json`'s stdout must stay parseable.
func (p *phaseClock) report(w io.Writer, requested bool) {
	if p == nil {
		return
	}
	total := time.Since(p.start)
	if !requested && total < slowPhaseThreshold {
		return
	}
	if !requested {
		_, _ = fmt.Fprintf(w, "%s: this %s took %s — the breakdown below is printed unasked because it was slow.\n", p.verb, p.noun, total.Round(time.Millisecond))
	}
	labels := append([]string(nil), p.order...)
	sort.SliceStable(labels, func(i, j int) bool { return p.spent[labels[i]] > p.spent[labels[j]] })
	width := phaseLabelWidth
	for _, label := range labels {
		width = max(width, len(label))
	}
	for _, label := range labels {
		_, _ = fmt.Fprintf(w, "  %-*s %8s\n", width, label, p.spent[label].Round(time.Millisecond))
	}
	_, _ = fmt.Fprintf(w, "  %-*s %8s\n", width, "TOTAL", total.Round(time.Millisecond))
}
