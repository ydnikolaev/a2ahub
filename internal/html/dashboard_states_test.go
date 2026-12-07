package html

import (
	"context"
	"encoding/json"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ydnikolaev/a2ahub/internal/cache"
	"github.com/ydnikolaev/a2ahub/internal/fold"
	"github.com/ydnikolaev/a2ahub/internal/operational"
	"github.com/ydnikolaev/a2ahub/internal/space"
)

// federation-2026-12 P3: the dashboard shows each request's state, holds only
// what needs a move, orders history by event time, titles responses after
// their request and derives avatars from the system id. Each test below reads
// the view model, never the template: the template prints what Go carried.

var p3Now = time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

func TestToItemChipIsGatedOnStateNeverOnHolder(t *testing.T) {
	t.Parallel()

	since := p3Now.Add(-3 * time.Hour)
	cases := []struct {
		name     string
		item     cache.Item
		wantChip string
	}{
		{"submitted names nobody", cache.Item{Type: "work_request", State: "submitted"}, "not seen"},
		{"acknowledged is seen, not taken", cache.Item{Type: "work_request", State: "acknowledged", StateBy: "sky"}, "seen by sky, not taken"},
		{"accepted names the taker and since when", cache.Item{Type: "work_request", State: "accepted", Holder: "sky", HolderSince: since}, "taken by sky since 2026-12-07T09:00:00Z"},
		{"in progress is a report, not presence", cache.Item{Type: "work_request", State: "in_progress", Holder: "sky", HolderSince: since}, "start reported by sky at 2026-12-07T09:00:00Z"},
		{"responded survives a holder", cache.Item{Type: "work_request", State: "responded", StateBy: "sky", Holder: "sky", HolderSince: since}, "answered by sky"},
		{"declined keeps a holder but names none", cache.Item{Type: "work_request", State: "declined", Holder: "sky", HolderSince: since}, ""},
		{"closed keeps a holder but names none", cache.Item{Type: "work_request", State: "closed", Holder: "sky", HolderSince: since}, ""},
		{"a decision has no holder to name", cache.Item{Type: "decision", State: "proposed", Holder: "sky"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := toItem(tc.item, p3Now, "atlas", openItemIndex{})
			if got.StateChip.EN != tc.wantChip {
				t.Errorf("StateChip.EN = %q, want %q", got.StateChip.EN, tc.wantChip)
			}
			if (got.StateChip.RU == "") != (tc.wantChip == "") {
				t.Errorf("StateChip.RU = %q with EN %q: both locales say something or neither does", got.StateChip.RU, got.StateChip.EN)
			}
			if got.StateChip.EN == "Awaiting a move" {
				t.Errorf("StateChip = %q: the open-outcome label is not a state chip", got.StateChip.EN)
			}
		})
	}
}

func TestAnsweredWithoutAcceptStaysVisibleAfterTheStateLeavesResponded(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		state      string
		wantInChip bool
		wantNote   bool
	}{
		{"responded", true, false}, // the chip says it; a second pill would repeat it
		{"verified", false, true},  // the chip is empty; the fact must not vanish
		{"closed", false, true},
	} {
		got := toItem(cache.Item{Type: "work_request", State: tc.state, StateBy: "sky", AnsweredWithoutAccept: true}, p3Now, "atlas", openItemIndex{})
		if !got.AnsweredWithoutAccept {
			t.Errorf("state %s: AnsweredWithoutAccept = false, want the flag carried", tc.state)
		}
		if in := strings.Contains(got.StateChip.EN, "answered without accept"); in != tc.wantInChip {
			t.Errorf("state %s: StateChip.EN = %q, flag in chip = %v, want %v", tc.state, got.StateChip.EN, in, tc.wantInChip)
		}
		if note := got.AnsweredNote.EN != ""; note != tc.wantNote {
			t.Errorf("state %s: AnsweredNote = %+v, want present = %v", tc.state, got.AnsweredNote, tc.wantNote)
		}
		if tc.wantNote && got.AnsweredNote.RU == "" {
			t.Errorf("state %s: AnsweredNote.RU is empty", tc.state)
		}
	}
}

// TestStateChipEnglishEqualsCacheHolderPhrase is the drift guard: the chip is
// composed in this package in both locales, and its EN half must equal P2's
// cache.HolderPhrase / cache.NextMovePhrase byte for byte over every state
// those functions handle, so the two wordings cannot part ways unseen.
func TestStateChipEnglishEqualsCacheHolderPhrase(t *testing.T) {
	t.Parallel()

	since := p3Now.Add(-90 * time.Minute)
	holder := cache.SenderState{Holder: "sky", HolderSince: since}
	flagged := cache.SenderState{Holder: "sky", HolderSince: since, AnsweredWithoutAccept: true}
	facts := []struct {
		name  string
		facts cache.SenderFacts
	}{
		{"submitted", cache.SenderFacts{Type: fold.KindWorkRequest, State: "submitted"}},
		{"acknowledged by a named system", cache.SenderFacts{Type: fold.KindWorkRequest, State: "acknowledged", StateBy: "sky"}},
		{"acknowledged by nobody recorded", cache.SenderFacts{Type: fold.KindWorkRequest, State: "acknowledged"}},
		{"accepted", cache.SenderFacts{Type: fold.KindWorkRequest, State: "accepted", SenderState: holder}},
		{"accepted with no time", cache.SenderFacts{Type: fold.KindWorkRequest, State: "accepted", SenderState: cache.SenderState{Holder: "sky"}}},
		{"in progress", cache.SenderFacts{Type: fold.KindQuestion, State: "in_progress", SenderState: holder}},
		{"blocked and held", cache.SenderFacts{Type: fold.KindWorkRequest, State: "blocked", SenderState: holder}},
		{"blocked and never taken", cache.SenderFacts{Type: fold.KindWorkRequest, State: "blocked"}},
		{"responded", cache.SenderFacts{Type: fold.KindWorkRequest, State: "responded", StateBy: "sky", SenderState: holder}},
		{"responded without a recorded system", cache.SenderFacts{Type: fold.KindWorkRequest, State: "responded"}},
		{"responded without accept", cache.SenderFacts{Type: fold.KindWorkRequest, State: "responded", StateBy: "sky", SenderState: flagged}},
		{"declined", cache.SenderFacts{Type: fold.KindWorkRequest, State: "declined", SenderState: holder}},
		{"closed", cache.SenderFacts{Type: fold.KindWorkRequest, State: "closed", SenderState: flagged}},
		{"a terminal state", cache.SenderFacts{Type: fold.KindWorkRequest, State: "withdrawn", SenderState: holder}},
		{"a decision", cache.SenderFacts{Type: fold.KindDecision, State: "proposed", SenderState: holder}},
	}
	for _, tc := range facts {
		t.Run("chip/"+tc.name, func(t *testing.T) {
			t.Parallel()
			got, want := stateChipText(tc.facts), cache.HolderPhrase(tc.facts)
			if got.EN != want {
				t.Errorf("chip EN = %q, want cache.HolderPhrase = %q", got.EN, want)
			}
			if (got.RU == "") != (want == "") {
				t.Errorf("chip RU = %q beside EN %q: a locale may not say less than the other", got.RU, got.EN)
			}
		})
	}

	moves := []struct {
		name     string
		waiting  []string
		expected string
	}{
		{"mine", []string{"atlas"}, "verify"},
		{"mine among others", []string{"sky", "atlas"}, "verify"},
		{"theirs", []string{"sky"}, "respond"},
		{"padded transition", []string{"sky"}, " respond "},
		{"nobody owes", nil, "respond"},
		{"nothing expected", []string{"sky"}, ""},
	}
	for _, tc := range moves {
		t.Run("move/"+tc.name, func(t *testing.T) {
			t.Parallel()
			got, want := nextMoveText(tc.waiting, tc.expected, "atlas"), cache.NextMovePhrase(tc.waiting, tc.expected, "atlas")
			if got.EN != want {
				t.Errorf("next move EN = %q, want cache.NextMovePhrase = %q", got.EN, want)
			}
			if (got.RU == "") != (want == "") {
				t.Errorf("next move RU = %q beside EN %q", got.RU, got.EN)
			}
		})
	}
}

func TestStateChipRussianHalf(t *testing.T) {
	t.Parallel()

	since := p3Now.Add(-time.Hour)
	holder := cache.SenderState{Holder: "sky", HolderSince: since}
	cases := []struct {
		name  string
		facts cache.SenderFacts
		want  string
	}{
		{"submitted", cache.SenderFacts{Type: fold.KindWorkRequest, State: "submitted"}, "не просмотрено"},
		{"accepted", cache.SenderFacts{Type: fold.KindWorkRequest, State: "accepted", SenderState: holder}, "взято в работу: sky с 2026-12-07T11:00:00Z"},
		{"responded without accept", cache.SenderFacts{Type: fold.KindWorkRequest, State: "responded", StateBy: "sky", SenderState: cache.SenderState{AnsweredWithoutAccept: true}}, "отвечено: sky (без принятия в работу)"},
	}
	for _, tc := range cases {
		if got := stateChipText(tc.facts).RU; got != tc.want {
			t.Errorf("%s: chip RU = %q, want %q", tc.name, got, tc.want)
		}
	}
	if got := nextMoveText([]string{"atlas"}, "verify", "atlas").RU; got != "ваш ход: verify" {
		t.Errorf("next move RU = %q, want %q", got, "ваш ход: verify")
	}
	if got := nextMoveText([]string{"sky"}, "respond", "atlas").RU; got != "чужой ход: respond" {
		t.Errorf("next move RU = %q, want %q", got, "чужой ход: respond")
	}
}

func TestToItemNextMoveReadsTheVerdictAndNames(t *testing.T) {
	t.Parallel()

	mine := toItem(cache.Item{Type: "work_request", State: "responded", WaitingOn: []string{"atlas"}, ExpectedTransition: "verify"}, p3Now, "atlas", openItemIndex{})
	if mine.NextMove.EN != "yours: verify" {
		t.Errorf("NextMove = %+v, want EN %q", mine.NextMove, "yours: verify")
	}
	theirs := toItem(cache.Item{Type: "work_request", State: "submitted", WaitingOn: []string{"sky"}, ExpectedTransition: "accept"}, p3Now, "atlas", openItemIndex{})
	if theirs.NextMove.EN != "theirs: accept" {
		t.Errorf("NextMove = %+v, want EN %q", theirs.NextMove, "theirs: accept")
	}
	none := toItem(cache.Item{Type: "work_request", State: "closed"}, p3Now, "atlas", openItemIndex{})
	if none.NextMove != (LocalizedText{}) {
		t.Errorf("NextMove = %+v, want empty when nothing is owed", none.NextMove)
	}
}

func TestThreadOpenItemCarriesTheSameChipAsTheItem(t *testing.T) {
	t.Parallel()

	since := p3Now.Add(-time.Hour)
	result := cache.ThreadResult{
		Thread: "thread:t", Space: "s", Order: cache.ThreadOrderCommitted,
		Artifacts: []cache.ThreadArtifact{{ID: "XW-1", Type: "work_request", From: "atlas", Title: "Fix it", State: "accepted"}},
		OpenItems: []cache.OpenItem{{
			ID: "XW-1", Type: "work_request", State: "accepted", WaitingOn: []string{"sky"}, ExpectedTransition: "respond",
			Holder: "sky", HolderSince: since, AnsweredWithoutAccept: false,
		}},
	}
	view := toThreadViewWithMappedItems(result, "atlas", nil)
	got := view.OpenItems[0]
	if want := "taken by sky since " + since.Format(time.RFC3339); got.StateChip.EN != want {
		t.Errorf("OpenItem.StateChip = %+v, want EN %q", got.StateChip, want)
	}
	if got.NextMove.EN != "theirs: respond" || got.NextMove.RU != "чужой ход: respond" {
		t.Errorf("OpenItem.NextMove = %+v, want theirs: respond in both locales", got.NextMove)
	}
}

func TestProjectMoveSetSelectsYourMoveBlockedAndOverdueWithCounts(t *testing.T) {
	t.Parallel()

	inbox := []cache.Item{
		{Space: "s", ID: "XW-mine", State: "accepted", YourMove: true},
		{Space: "s", ID: "XW-blocked", State: "blocked"},
		{Space: "s", ID: "XW-late", State: "submitted", Overdue: true},
		{Space: "s", ID: "XW-both", State: "blocked", YourMove: true, Overdue: true},
		{Space: "s", ID: "XW-quiet", State: "acknowledged"},
		{Space: "s", ID: "XW-done", State: "closed", Terminal: true, YourMove: true},
	}
	outbox := []cache.Item{
		{Space: "s", ID: "XW-sent", State: "submitted", WaitingOn: []string{"sky"}},
		{Space: "s", ID: "XW-mine", State: "accepted", YourMove: true}, // the same document seen from both sides
	}
	mapped := map[dashboardItemKey]Item{}
	for _, item := range append(append([]cache.Item{}, inbox...), outbox...) {
		mapped[dashboardItemKey{space: item.Space, id: item.ID}] = Item{Space: item.Space, ID: item.ID, State: item.State}
	}

	got := projectMoveSet(inbox, outbox, p3Now, mapped)

	ids := make([]string, 0, len(got.Items))
	for _, item := range got.Items {
		ids = append(ids, item.ID)
	}
	// cache.OrderAttention: YourMove first (tie by id), then the rest by id.
	if want := []string{"XW-both", "XW-mine", "XW-blocked", "XW-late"}; !reflect.DeepEqual(ids, want) {
		t.Errorf("Items = %v, want %v", ids, want)
	}
	if got.YourMove != 2 || got.Blocked != 2 || got.Overdue != 2 {
		t.Errorf("counts = yourMove %d blocked %d overdue %d, want 2 2 2", got.YourMove, got.Blocked, got.Overdue)
	}
	if got.Window.Total != 4 || got.Window.Shown != 4 || got.Window.Truncated {
		t.Errorf("Window = %+v, want total 4 shown 4 untruncated", got.Window)
	}
	// XW-quiet (inbox) and XW-sent (outbox) are open and need no move; XW-done is terminal and in no count.
	if got.Rest != 2 {
		t.Errorf("Rest = %d, want 2", got.Rest)
	}
	// The count is the length of the list the Overview's link opens: the
	// Exchange drill-down shows RestItems, so Rest must be its window's total.
	restIDs := make([]string, 0, len(got.RestItems))
	for _, item := range got.RestItems {
		restIDs = append(restIDs, item.ID)
	}
	sort.Strings(restIDs)
	if want := []string{"XW-quiet", "XW-sent"}; !reflect.DeepEqual(restIDs, want) {
		t.Errorf("RestItems = %v, want %v", restIDs, want)
	}
	if got.RestWindow.Total != got.Rest || got.RestWindow.Shown != 2 || got.RestWindow.Truncated {
		t.Errorf("RestWindow = %+v, want total %d shown 2 untruncated: the printed count must equal the list behind the link", got.RestWindow, got.Rest)
	}
}

// The Overview shows the timeline rows of the threads that need a move and no
// other (US-2: it had rendered all 317 open threads as identical "Awaiting a
// move" cards). The set is chosen here, in attention order, each thread once;
// scopeThreads then says how many of them the snapshot carries a row for and
// how many of the snapshot's threads need no move.
func TestMoveSetNamesTheThreadsThatNeedAMove(t *testing.T) {
	t.Parallel()

	inbox := []cache.Item{
		{Space: "s", ID: "XW-a", State: "submitted", Thread: "thread:a", YourMove: true},
		{Space: "s", ID: "XW-a2", State: "accepted", Thread: "thread:a", YourMove: true}, // same thread, listed once
		{Space: "s", ID: "XW-b", State: "blocked", Thread: "thread:b"},
		{Space: "s", ID: "XW-quiet", State: "acknowledged", Thread: "thread:quiet"},
		{Space: "s", ID: "XW-loose", State: "submitted", YourMove: true}, // no thread, no row
	}
	got := projectMoveSet(inbox, nil, p3Now, nil)
	want := []MoveThread{{Space: "s", Thread: "thread:a"}, {Space: "s", Thread: "thread:b"}}
	if !reflect.DeepEqual(got.Threads, want) {
		t.Fatalf("Threads = %v, want %v", got.Threads, want)
	}

	snapshot := operational.Snapshot{
		Timeline: []operational.TimelineRow{
			{Space: "s", Thread: "thread:quiet"},
			{Space: "s", Thread: "thread:a"},
		},
		// thread:b is open but past the admitted prefix of 2 rows out of 5.
		TimelineWindow: operational.Window{Truncated: true, Total: 5, Shown: 2},
	}
	got.scopeThreads(snapshot)
	if wantWindow := (operational.Window{Truncated: true, Total: 2, Shown: 1}); got.ThreadWindow != wantWindow {
		t.Errorf("ThreadWindow = %+v, want %+v: one of the two threads has a row to show", got.ThreadWindow, wantWindow)
	}
	if got.ThreadsRest != 3 {
		t.Errorf("ThreadsRest = %d, want 3 (5 threads in the snapshot, 2 need a move)", got.ThreadsRest)
	}

	empty := projectMoveSet(nil, nil, p3Now, nil)
	if empty.Threads == nil {
		t.Errorf("Threads = nil, want an empty non-nil slice (JSON must say [])")
	}
}

func TestProjectMoveSetIsEmptyNotNilWhenNothingNeedsAMove(t *testing.T) {
	t.Parallel()

	got := projectMoveSet([]cache.Item{{Space: "s", ID: "XW-1", State: "submitted"}}, nil, p3Now, nil)
	if got.Items == nil || len(got.Items) != 0 {
		t.Errorf("Items = %#v, want an empty non-nil slice (the page reads length, JSON must say [])", got.Items)
	}
	if got.Rest != 1 || got.Window.Total != 0 {
		t.Errorf("Rest = %d, Window = %+v, want rest 1 and total 0", got.Rest, got.Window)
	}
}

func TestResponsesAreTitledAfterTheirRequest(t *testing.T) {
	t.Parallel()

	result := cache.ThreadResult{
		Thread: "thread:t", Space: "s", Order: cache.ThreadOrderCommitted,
		Artifacts: []cache.ThreadArtifact{
			{ID: "XW-1", Type: "work_request", From: "atlas", Title: "Rotate the <b>signing</b> key", State: "responded"},
			{ID: "XR-1", Type: "response", From: "sky", Title: "Response to XW-1", State: "submitted", Parent: "XW-1"},
			{ID: "XR-orphan", Type: "response", From: "sky", Title: "Response to XW-gone", State: "submitted", Parent: "XW-gone"},
		},
		Transcript: []cache.TranscriptEntry{
			{Seq: 1, Kind: "artifact", At: p3Now, Artifact: &cache.TranscriptArtifact{ID: "XW-1", Type: "work_request", Title: "Rotate the <b>signing</b> key"}},
			{Seq: 2, Kind: "artifact", At: p3Now.Add(time.Minute), Artifact: &cache.TranscriptArtifact{ID: "XR-1", Type: "response", Title: "Response to XW-1"}},
		},
	}
	view := toThreadViewWithMappedItems(result, "atlas", nil)

	const want = "Response to Rotate the <b>signing</b> key"
	if got := view.Artifacts[1].Title; got != want {
		t.Errorf("response artifact title = %q, want %q", got, want)
	}
	if got := view.Transcript[1].Artifact.Title; got != want {
		t.Errorf("response transcript title = %q, want %q", got, want)
	}
	if got := view.Artifacts[0].Title; got != "Rotate the <b>signing</b> key" {
		t.Errorf("request title = %q, want it untouched", got)
	}
	if got := view.Artifacts[2].Title; got != "Response to XW-gone" {
		t.Errorf("orphan response title = %q, want the title it was written with (its request is not in the thread)", got)
	}

	// Untrusted text stays data: the title is carried verbatim and the encoder
	// escapes it, so no markup survives into the embedded payload.
	payload, err := json.Marshal(view.Artifacts[1])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(payload), "<b>") {
		t.Errorf("payload carries a raw tag: %s", payload)
	}

	index := buildResponseTitles([]cache.ThreadResult{result})
	items := []Item{{Space: "s", ID: "XR-1", Title: "Response to XW-1"}, {Space: "s", ID: "XW-1", Title: "Rotate the <b>signing</b> key"}, {Space: "other", ID: "XR-1", Title: "Response to XW-1"}}
	index.retitle(items)
	if items[0].Title != want || items[1].Title != "Rotate the <b>signing</b> key" || items[2].Title != "Response to XW-1" {
		t.Errorf("retitle = %q / %q / %q, want only the response in the thread's own space retitled", items[0].Title, items[1].Title, items[2].Title)
	}
}

func TestThreadHistoryIsOrderedByEventTimeAndNamesItsRequest(t *testing.T) {
	t.Parallel()

	at := func(minutes int) time.Time { return p3Now.Add(time.Duration(minutes) * time.Minute) }
	event := func(ulid, subject, transition string) *cache.TranscriptEvent {
		return &cache.TranscriptEvent{ULID: ulid, Subject: subject, Transition: transition, Actor: cache.TranscriptEventActor{Kind: "agent", Name: "claude", System: "sky"}}
	}
	result := cache.ThreadResult{
		Thread: "thread:t", Space: "s", Order: cache.ThreadOrderCommitted,
		Artifacts: []cache.ThreadArtifact{
			{ID: "XW-a", Type: "work_request", Title: "First ask", State: "accepted"},
			{ID: "XW-b", Type: "work_request", Title: "Second ask", State: "submitted"},
			{ID: "XC-c", Type: "contract", Title: "A contract", State: "published"},
		},
		// Committed order (Seq) disagrees with event time: the clone that wrote
		// seq 3 carried the earliest clock, seq 2 the latest.
		Transcript: []cache.TranscriptEntry{
			{Seq: 1, Kind: "artifact", At: at(10), Artifact: &cache.TranscriptArtifact{ID: "XW-a", Title: "First ask"}},
			{Seq: 2, Kind: "event", At: at(40), Event: event("E2", "XW-b", "acknowledge")},
			{Seq: 3, Kind: "event", At: at(5), Event: event("E3", "XW-a", "accept")},
			{Seq: 4, Kind: "artifact", At: at(20), Artifact: &cache.TranscriptArtifact{ID: "XC-c", Title: "A contract"}},
			{Seq: 4, Kind: "derived", Derived: &cache.TranscriptDerivedAdoption{ContractID: "XC-c", System: "sky", Major: 1}}, // no time of its own
			{Seq: 5, Kind: "event", At: at(20), Event: event("E5", "XW-a", "start")},
		},
	}
	view := toThreadViewWithMappedItems(result, "atlas", nil)

	var got []string
	for _, row := range view.Transcript {
		switch {
		case row.Event != nil:
			got = append(got, row.Event.ULID)
		case row.Artifact != nil:
			got = append(got, row.Artifact.ID)
		case row.Derived != nil:
			got = append(got, "adopt:"+row.Derived.ContractID)
		}
	}
	// E3(5) XW-a(10) XC-c(20) adopt(inherits 20, stays after XC-c) E5(20, committed after) E2(40)
	want := []string{"E3", "XW-a", "XC-c", "adopt:XC-c", "E5", "E2"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("history order = %v, want %v", got, want)
	}

	titles := map[string]string{}
	for _, row := range view.Transcript {
		if row.Event != nil {
			titles[row.Event.ULID] = row.Event.SubjectTitle
		}
	}
	if titles["E2"] != "Second ask" || titles["E3"] != "First ask" || titles["E5"] != "First ask" {
		t.Errorf("event subject titles = %v, want each line to name its own request's title", titles)
	}
}

func TestAssembleNodesCarryMonogramsFromTheSystemID(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	// Both participants carry the same owner prefix, as every local system does.
	manifest := space.Manifest{Space: "local", Schema: "space/v1", Participants: []space.Participant{
		{System: "sky", Section: "sky/", Status: fold.MembershipMember, Owners: []string{"local:sky"}},
		{System: "sketchdom", Section: "sketchdom/", Status: fold.MembershipMember, Owners: []string{"local:sketchdom"}},
		{System: "atlas", Section: "atlas/", Status: fold.MembershipMember, Owners: []string{"local:atlas"}},
	}}
	store := cache.NewStore("atlas", t.TempDir(),
		[]cache.SpaceMirror{{SpaceID: "local", Dir: dir, RepoURL: "file:///local", Manifest: manifest}}, time.Now, 0)

	data, err := Assemble(context.Background(), store, "", p3Now)
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	monos := map[string]string{}
	for _, node := range data.Nodes {
		monos[node.System] = node.Mono
	}
	if want := (map[string]string{"atlas": "AT", "sketchdom": "SK", "sky": "SY"}); !reflect.DeepEqual(monos, want) {
		t.Errorf("node monograms = %v, want %v", monos, want)
	}
	for system, mono := range monos {
		if mono == "LO" {
			t.Errorf("system %s reads %q, the monogram of the owner prefix", system, mono)
		}
	}
}
