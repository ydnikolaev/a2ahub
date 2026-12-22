package cli

import (
	"bytes"
	"fmt"
	"io"
	"sort"
	"strings"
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

// kidIndent is how far a stage of a group (Enter) is indented beneath it.
const kidIndent = 2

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
	verb, noun string
	now        func() time.Time // time.Now in production, a driven clock in tests
	start      time.Time
	last       time.Time
	order      []string
	spent      map[string]time.Duration
	// group is the open group, if any (Enter); kids holds the stages marked
	// while a group was open, per group, and kidOrder their first-seen order.
	group    string
	kids     map[string]map[string]time.Duration
	kidOrder map[string][]string
}

// newPhaseClock starts a clock on time.Now. verb prefixes the unasked line and
// noun names what was slow in it ("a2a html: this render took ..."). A test
// swaps the now field for a driven source and restarts start and last on it.
func newPhaseClock(verb, noun string) *phaseClock {
	now := time.Now()
	return &phaseClock{verb: verb, noun: noun, now: time.Now, start: now, last: now, spent: map[string]time.Duration{}}
}

// Mark closes the phase named by label. Phases are measured as the gap since
// the previous mark, so a caller adds one line per stage and nothing has to
// stay in step with anything else. A nil clock records nothing, so a caller
// that was not asked to time does not have to guard each call.
func (p *phaseClock) Mark(label string) {
	if p == nil {
		return
	}
	now := p.now()
	gap := now.Sub(p.last)
	p.last = now
	if p.group != "" && label != p.group {
		if p.kids == nil {
			p.kids, p.kidOrder = map[string]map[string]time.Duration{}, map[string][]string{}
		}
		if p.kids[p.group] == nil {
			p.kids[p.group] = map[string]time.Duration{}
		}
		if _, seen := p.kids[p.group][label]; !seen {
			p.kidOrder[p.group] = append(p.kidOrder[p.group], label)
		}
		p.kids[p.group][label] += gap
		return
	}
	if _, seen := p.spent[label]; !seen {
		p.order = append(p.order, label)
	}
	p.spent[label] += gap
	if label == p.group {
		p.group = ""
	}
}

// Enter opens a group named group: until Mark(group) closes it, every other
// mark is a stage OF the group and prints indented beneath it, while the
// group's own row is its wall time (its stages plus whatever follows the last
// stage). It exists because one verb stage (`a2a html`'s assemble) wraps work
// that names its own stages through a recorder in the context, and the stage
// must keep its place in the table while saying where its time went. A nil
// clock records nothing.
func (p *phaseClock) Enter(group string) {
	if p == nil {
		return
	}
	p.group = group
}

// total is a row's time: its own gap plus every stage marked inside it.
func (p *phaseClock) total(label string) time.Duration {
	d := p.spent[label]
	for _, spent := range p.kids[label] {
		d += spent
	}
	return d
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

// hold keeps the run's stderr back until the table is written, so a failed or
// refused run ends on its reason and not on TOTAL: `defer clock.hold(...)()`.
// requested is read when the run ends: a verb may learn it after that line.
func (p *phaseClock) hold(stdio *IO, requested *bool) func() {
	said := &bytes.Buffer{}
	out := stdio.Stderr
	stdio.Stderr = said
	return func() {
		p.report(out, *requested)
		_, _ = out.Write(said.Bytes())
	}
}

// report writes the breakdown to w when asked, or unasked when the run was
// slow enough to notice. It goes to STDERR: this is a diagnostic about the
// run, not part of the artifact, and `--json`'s stdout must stay parseable.
func (p *phaseClock) report(w io.Writer, requested bool) {
	if p == nil {
		return
	}
	total := p.now().Sub(p.start)
	if !requested && total < slowPhaseThreshold {
		return
	}
	if !requested {
		_, _ = fmt.Fprintf(w, "%s: this %s took %s — the breakdown below is printed unasked because it was slow.\n", p.verb, p.noun, total.Round(time.Millisecond))
	}
	labels := append([]string(nil), p.order...)
	sort.SliceStable(labels, func(i, j int) bool { return p.total(labels[i]) > p.total(labels[j]) })
	width := phaseLabelWidth
	for _, label := range labels {
		width = max(width, len(label))
		for _, kid := range p.kidOrder[label] {
			width = max(width, len(kid)+kidIndent)
		}
	}
	for _, label := range labels {
		_, _ = fmt.Fprintf(w, "  %-*s %8s\n", width, label, p.total(label).Round(time.Millisecond))
		kids := append([]string(nil), p.kidOrder[label]...)
		sort.SliceStable(kids, func(i, j int) bool { return p.kids[label][kids[i]] > p.kids[label][kids[j]] })
		for _, kid := range kids {
			_, _ = fmt.Fprintf(w, "  %s%-*s %8s\n", strings.Repeat(" ", kidIndent), width-kidIndent, kid, p.kids[label][kid].Round(time.Millisecond))
		}
	}
	_, _ = fmt.Fprintf(w, "  %-*s %8s\n", width, "TOTAL", total.Round(time.Millisecond))
}
