package html

import (
	"sort"
	"time"

	"github.com/ydnikolaev/a2ahub/internal/cache"
	"github.com/ydnikolaev/a2ahub/internal/fold"
	"github.com/ydnikolaev/a2ahub/internal/operational"
)

// DashboardMoveSet is the Overview's own selection of what needs a move
// (federation-2026-12 P3, AC2): an open exchange this system must act on
// (YourMove), a blocked one, or one past its deadline (Overdue). The selection
// and the counts are computed here, once, from facts cache already carries on
// each Item; the browser lists Items and prints the numbers, and neither
// selects nor counts.
//
// A document can need a move for more than one reason, so the per-kind counts
// overlap: YourMove + Blocked + Overdue may exceed Window.Total, which counts
// each document once.
type DashboardMoveSet struct {
	Items  []Item             `json:"items"`
	Window operational.Window `json:"window"`
	// YourMove, Blocked and Overdue count the documents that need a move for
	// that reason, over the whole open set rather than the admitted prefix.
	YourMove int `json:"yourMove"`
	Blocked  int `json:"blocked"`
	Overdue  int `json:"overdue"`
	// Rest counts the open inbox and outbox documents that need no move, and
	// RestItems/RestWindow are the list that count stands for: the Overview
	// links "the rest" to this list (Exchange drill-down "needMoveRest") and not
	// to a screen that happens to show something larger, so the number printed
	// beside the link is the number of documents behind it. Rest always equals
	// RestWindow.Total; RestItems is the newest-first admitted prefix.
	Rest       int                `json:"rest"`
	RestItems  []Item             `json:"restItems"`
	RestWindow operational.Window `json:"restWindow"`
	// Threads are the threads of the documents that need a move, each once, in
	// the attention order of their first document: the Overview shows the
	// operational timeline rows of these threads and no other (federation-2026-12
	// P3, US-2: the Overview had rendered every open thread, 317 identical
	// "Awaiting a move" cards). ThreadWindow counts them: Total is every such
	// thread, Shown those the snapshot's admitted timeline carries a row for.
	// ThreadsRest counts the snapshot's other threads, which the Threads screen
	// lists; the Overview prints it beside its link there.
	Threads      []MoveThread       `json:"threads"`
	ThreadWindow operational.Window `json:"threadWindow"`
	ThreadsRest  int                `json:"threadsRest"`
}

// MoveThread names one operational timeline row by its key.
type MoveThread struct {
	Space  string `json:"space"`
	Thread string `json:"thread"`
}

// scopeThreads judges the move set's threads against the operational snapshot
// the page carries: which of them have a timeline row to show, and how many of
// the snapshot's threads need no move.
func (s *DashboardMoveSet) scopeThreads(snapshot operational.Snapshot) {
	rows := make(map[MoveThread]bool, len(snapshot.Timeline))
	for _, row := range snapshot.Timeline {
		rows[MoveThread{Space: row.Space, Thread: row.Thread}] = true
	}
	shown := 0
	for _, thread := range s.Threads {
		if rows[thread] {
			shown++
		}
	}
	total := len(s.Threads)
	s.ThreadWindow = operational.Window{Truncated: shown < total, Total: total, Shown: shown}
	s.ThreadsRest = max(snapshot.TimelineWindow.Total-total, 0)
}

// needsMove reports why-or-not an open document belongs on the Overview. It
// reads carried facts only: YourMove and Overdue are cache's verdicts, and
// blocked is the lifecycle state itself.
func needsMove(item cache.Item) bool {
	return item.YourMove || item.Overdue || item.State == string(fold.StateBlocked)
}

// projectMoveSet selects the open inbox and outbox documents that need a move,
// in cache's attention order, and counts them by kind. A document that is in
// both collections (a system writing to itself) is judged once.
func projectMoveSet(inbox, outbox []cache.Item, now time.Time, mapped map[dashboardItemKey]Item) DashboardMoveSet {
	set := DashboardMoveSet{Items: []Item{}, RestItems: []Item{}, Threads: []MoveThread{}}
	var rest []cache.Item
	seen := make(map[dashboardItemKey]bool, len(inbox)+len(outbox))
	var need []cache.Item
	for _, collection := range [][]cache.Item{inbox, outbox} {
		for _, item := range collection {
			key := dashboardItemKey{space: item.Space, id: item.ID}
			if item.Terminal || seen[key] {
				continue
			}
			seen[key] = true
			if !needsMove(item) {
				rest = append(rest, item)
				continue
			}
			need = append(need, item)
			if item.YourMove {
				set.YourMove++
			}
			if item.State == string(fold.StateBlocked) {
				set.Blocked++
			}
			if item.Overdue {
				set.Overdue++
			}
		}
	}
	need = cache.OrderAttention(need, now)
	threadSeen := make(map[MoveThread]bool, len(need))
	for _, item := range need {
		thread := MoveThread{Space: item.Space, Thread: item.Thread}
		if item.Thread == "" || threadSeen[thread] {
			continue
		}
		threadSeen[thread] = true
		set.Threads = append(set.Threads, thread)
	}
	ordered := projectMappedItems(need, mapped)
	set.Items, set.Window = admitPrefix(ordered, maximumDashboardAggregateItems)
	restItems := projectMappedItems(rest, mapped)
	sort.SliceStable(restItems, func(i, j int) bool { return exchangeItemComesBefore(restItems[i], restItems[j]) })
	set.RestItems, set.RestWindow = admitPrefix(restItems, maximumDashboardAggregateItems)
	set.Rest = set.RestWindow.Total
	return set
}
