package html

import (
	"sort"

	"github.com/ydnikolaev/a2ahub/internal/cache"
	"github.com/ydnikolaev/a2ahub/internal/fold"
)

// responseTitlePrefix opens the title of a response card.
const responseTitlePrefix = "Response to "

// responseTitleIndex maps a response artifact to the title it is shown under:
// "Response to <its request's title>". A response is created titled
// "Response to <request id>" (the CLI and MCP respond verbs), which is what
// 112 cards of one space read as; the request's title is the thing a reader
// can tell them apart by (federation-2026-12 P3, AC4).
//
// The index is built from the thread results, where a response's `parent` and
// the request's title are both carried, so no second artifact read is needed.
// A response whose parent is not a rendered member of its thread, or whose
// parent has no title, is absent: it keeps the title it was written with
// rather than gaining one this layer cannot back.
//
// Titles are untrusted data. They are concatenated, never interpreted, and
// reach the page through the same textContent-only path as every other title.
type responseTitleIndex map[dashboardItemKey]string

func buildResponseTitles(results []cache.ThreadResult) responseTitleIndex {
	index := responseTitleIndex{}
	for _, result := range results {
		for key, title := range responseTitlesOf(result) {
			index[key] = title
		}
	}
	return index
}

func responseTitlesOf(result cache.ThreadResult) responseTitleIndex {
	titles := make(map[string]string, len(result.Artifacts))
	for _, artifact := range result.Artifacts {
		titles[artifact.ID] = artifact.Title
	}
	out := responseTitleIndex{}
	for _, artifact := range result.Artifacts {
		if fold.Kind(artifact.Type) != fold.KindResponse || artifact.Parent == "" {
			continue
		}
		if parentTitle := titles[artifact.Parent]; parentTitle != "" {
			out[dashboardItemKey{space: result.Space, id: artifact.ID}] = responseTitlePrefix + parentTitle
		}
	}
	return out
}

// retitle replaces the title of every response in items that the index knows.
func (index responseTitleIndex) retitle(items []Item) {
	for i := range items {
		if title, ok := index[dashboardItemKey{space: items[i].Space, id: items[i].ID}]; ok {
			items[i].Title = title
		}
	}
}

// historyAscending orders a thread's transcript by event time, oldest first,
// and returns a fresh slice (federation-2026-12 P3, AC3). The cache hands rows
// over in committed order, which is the order Git saw them and not always the
// order they happened in; the page lists the history newest first by reversing
// THIS order, so the one fact that decides what a reader sees first is
// computed here rather than inferred from commit sequence in the browser.
//
// A row with no time of its own (a contract adoption read from the consumer's
// registry) takes the time of the row before it, so it stays next to the
// document it names instead of sinking to the start. Rows with equal times
// keep their committed order.
func historyAscending(entries []cache.TranscriptEntry) []cache.TranscriptEntry {
	type keyed struct {
		entry cache.TranscriptEntry
		key   int64
	}
	rows := make([]keyed, len(entries))
	var carried int64
	for i, entry := range entries {
		if !entry.At.IsZero() {
			carried = entry.At.UnixNano()
		}
		rows[i] = keyed{entry: entry, key: carried}
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].key < rows[j].key })
	out := make([]cache.TranscriptEntry, len(rows))
	for i, row := range rows {
		out[i] = row.entry
	}
	return out
}
