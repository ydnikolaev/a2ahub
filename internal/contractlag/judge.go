// Package contractlag judges contract version lag: which systems are pinned
// below their provider's latest major, and whether any of them is past the
// grace the provider declared. It is pure. It imports only the standard
// library, takes `now` as a parameter, and does no I/O, so the CLI verb, the
// MCP action and the doctor line read one verdict and add no rule of their own
// (R-19).
package contractlag

import (
	"sort"
	"time"
)

// The closed vocabularies of a Report.
const (
	SideConsumer = "consumer"
	SideProvider = "provider"

	GraceNone     = "none"
	GraceWithin   = "within"
	GracePast     = "past"
	GraceUnjudged = "unjudged"

	VerdictClean      = "clean"
	VerdictObjections = "objections"
	VerdictUnmeasured = "unmeasured"

	// SourceLocalMirror says where the read came from: the mirror on disk, never
	// a live fetch.
	SourceLocalMirror = "local-mirror"
)

// Pairing is one consumer-to-provider pin that sits below the provider's latest
// major, as the cache read found it.
type Pairing struct {
	Side          string
	Space         string
	Contract      string
	Consumer      string
	Provider      string
	PinnedMajor   int
	LatestVersion string
	LatestMajor   int
	// AboveSince is when the first version above the pin was published: the
	// moment the pin fell behind. Zero when it is unknown.
	AboveSince time.Time
	// Grace is the raw x_lag_grace_days value off the provider's descriptor
	// (nil when absent), judged here by ParseGrace and nowhere else.
	Grace any
	// Fault is why the read could not compare this pairing's majors at all.
	// A non-empty Fault makes the row unjudged, never absent.
	Fault string
}

// SpaceFact is one connected space's sync fact. LastSync is zero when the
// mirror was never synced.
type SpaceFact struct {
	Space    string
	LastSync time.Time
	Stale    bool
}

// Degradation names one registry input the read could not include. It carries
// the cache's degradation verbatim.
type Degradation struct {
	Space  string `json:"space"`
	System string `json:"system"`
	Path   string `json:"path"`
	Code   string `json:"code"`
	Reason string `json:"reason"`
}

// Input is everything Judge needs; the cache builds it from the mirror.
type Input struct {
	Pairings     []Pairing
	Complete     bool
	Degradations []Degradation
	Spaces       []SpaceFact
}

// Row is one judged pairing.
type Row struct {
	Side          string `json:"side"`
	Space         string `json:"space"`
	Contract      string `json:"contract"`
	Consumer      string `json:"consumer"`
	Provider      string `json:"provider"`
	PinnedMajor   int    `json:"pinned_major"`
	LatestVersion string `json:"latest_version"`
	LatestMajor   int    `json:"latest_major"`
	AboveSince    string `json:"above_since,omitempty"`
	GraceDays     *int   `json:"grace_days,omitempty"`
	GraceEnds     string `json:"grace_ends,omitempty"`
	GraceState    string `json:"grace_state"`
	Reason        string `json:"reason,omitempty"`
}

// SpaceSync is one space's last sync as the report states it. LastSync and
// AgeSeconds are null when the mirror was never synced.
type SpaceSync struct {
	Name       string  `json:"name"`
	LastSync   *string `json:"last_sync"`
	AgeSeconds *int64  `json:"age_seconds"`
	Stale      bool    `json:"stale"`
}

// Report is the one read both surfaces return. Its JSON is the `--json` output
// of `a2a contract lag` and the result of the MCP `lag` action.
type Report struct {
	Source       string        `json:"source"`
	Verdict      string        `json:"verdict"`
	Complete     bool          `json:"complete"`
	Past         int           `json:"past"`
	Unjudged     int           `json:"unjudged"`
	Degradations []Degradation `json:"degradations"`
	Spaces       []SpaceSync   `json:"spaces"`
	Rows         []Row         `json:"rows"`
}

// Judge turns the cache's pairings into a Report. A past row is a measured
// failure and wins over an incomplete read; an incomplete read or an unjudged
// row leaves the verdict unmeasured, never clean.
func Judge(in Input, now time.Time) Report {
	report := Report{
		Source: SourceLocalMirror, Complete: in.Complete,
		Degradations: append([]Degradation{}, in.Degradations...),
		Spaces:       judgeSpaces(in.Spaces, now),
		Rows:         make([]Row, 0, len(in.Pairings)),
	}
	for _, pairing := range in.Pairings {
		row := judgeRow(pairing, now)
		switch row.GraceState {
		case GracePast:
			report.Past++
		case GraceUnjudged:
			report.Unjudged++
		}
		report.Rows = append(report.Rows, row)
	}
	sort.SliceStable(report.Rows, func(i, j int) bool {
		return report.Rows[i].Side == SideConsumer && report.Rows[j].Side != SideConsumer
	})
	switch {
	case report.Past > 0:
		report.Verdict = VerdictObjections
	case !report.Complete || report.Unjudged > 0:
		report.Verdict = VerdictUnmeasured
	default:
		report.Verdict = VerdictClean
	}
	return report
}

func judgeSpaces(facts []SpaceFact, now time.Time) []SpaceSync {
	out := make([]SpaceSync, 0, len(facts))
	for _, fact := range facts {
		sync := SpaceSync{Name: fact.Space, Stale: fact.Stale}
		if !fact.LastSync.IsZero() {
			last := fact.LastSync.UTC().Format(time.RFC3339)
			age := int64(now.Sub(fact.LastSync) / time.Second)
			sync.LastSync, sync.AgeSeconds = &last, &age
		}
		out = append(out, sync)
	}
	return out
}

func judgeRow(p Pairing, now time.Time) Row {
	row := Row{
		Side: p.Side, Space: p.Space, Contract: p.Contract, Consumer: p.Consumer, Provider: p.Provider,
		PinnedMajor: p.PinnedMajor, LatestVersion: p.LatestVersion, LatestMajor: p.LatestMajor,
	}
	if !p.AboveSince.IsZero() {
		row.AboveSince = p.AboveSince.UTC().Format(time.RFC3339)
	}
	days, declared, err := ParseGrace(p.Grace)
	switch {
	case p.Fault != "":
		row.GraceState, row.Reason = GraceUnjudged, p.Fault
	case err != nil:
		row.GraceState, row.Reason = GraceUnjudged, err.Error()
	case !declared:
		row.GraceState = GraceNone
	default:
		row.GraceDays = &days
		if p.AboveSince.IsZero() {
			row.GraceState = GraceUnjudged
			row.Reason = "the publish date of the first version above the pin is unknown"
			return row
		}
		ends := p.AboveSince.Add(time.Duration(days) * 24 * time.Hour)
		row.GraceEnds = ends.UTC().Format(time.RFC3339)
		row.GraceState = GraceWithin
		if !now.Before(ends) {
			row.GraceState = GracePast
		}
	}
	return row
}
