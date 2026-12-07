package cache

import (
	"context"
	"testing"
	"time"

	"github.com/ydnikolaev/a2ahub/internal/fold"
	"github.com/ydnikolaev/a2ahub/internal/space"
)

// ev is one committed event on subject "XW-1" at minute `min` past a fixed
// origin; its ULID is "E<min>" so a flag can name it.
type senderEv struct {
	min        int
	transition string
	system     string
	subject    string
}

func senderArtifact(kind fold.Kind, evs []senderEv, flagged ...int) foldedArtifact {
	origin := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	fa := foldedArtifact{
		Env:     envelopeProbe{ID: "XW-1", Type: string(kind), From: "sender"},
		Result:  fold.Result{Kind: kind},
		EventAt: map[string]time.Time{},
	}
	for _, e := range evs {
		ulid := ulidFor(e.min)
		subject := e.subject
		if subject == "" {
			subject = "XW-1"
		}
		fa.Events = append(fa.Events, fold.Event{ULID: ulid, Subject: subject, Transition: e.transition, Actor: fold.Actor{System: e.system}})
		fa.EventAt[ulid] = origin.Add(time.Duration(e.min) * time.Minute)
	}
	for _, m := range flagged {
		fa.Result.Flags = append(fa.Result.Flags, fold.Flag{Kind: fold.FlagIllegalTransition, EventULID: ulidFor(m), Subject: "XW-1"})
	}
	return fa
}

func ulidFor(min int) string { return "E" + string(rune('A'+min)) }

func at(min int) time.Time {
	return time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC).Add(time.Duration(min) * time.Minute)
}

func TestSenderStateOf(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		kind    fold.Kind
		events  []senderEv
		flagged []int
		canon   func(string) string
		want    SenderState
	}{
		{name: "submitted: no events", kind: fold.KindWorkRequest},
		{name: "acknowledged only: seen is not taken", kind: fold.KindWorkRequest,
			events: []senderEv{{1, fold.TAcknowledge, "beta", ""}}},
		{name: "accepted", kind: fold.KindWorkRequest,
			events: []senderEv{{1, fold.TAcknowledge, "beta", ""}, {2, fold.TAccept, "beta", ""}},
			want:   SenderState{Holder: "beta", HolderSince: at(2)}},
		{name: "in progress: the start is the latest take", kind: fold.KindWorkRequest,
			events: []senderEv{{1, fold.TAccept, "beta", ""}, {3, fold.TStart, "beta", ""}},
			want:   SenderState{Holder: "beta", HolderSince: at(3)}},
		{name: "responded after accept: not flagged", kind: fold.KindWorkRequest,
			events: []senderEv{{1, fold.TAccept, "beta", ""}, {4, fold.TRespond, "beta", ""}},
			want:   SenderState{Holder: "beta", HolderSince: at(1)}},
		{name: "work request responded with no accept: flagged", kind: fold.KindWorkRequest,
			events: []senderEv{{1, fold.TAcknowledge, "beta", ""}, {4, fold.TRespond, "beta", ""}},
			want:   SenderState{AnsweredWithoutAccept: true}},
		{name: "question responded with no accept: never flagged", kind: fold.KindQuestion,
			events: []senderEv{{1, fold.TAcknowledge, "beta", ""}, {4, fold.TRespond, "beta", ""}}},
		{name: "blocked after start: holder survives", kind: fold.KindWorkRequest,
			events: []senderEv{{1, fold.TAccept, "beta", ""}, {2, fold.TStart, "beta", ""}, {3, fold.TBlock, "gamma", ""}},
			want:   SenderState{Holder: "beta", HolderSince: at(2)}},
		{name: "re-accept by a different system: latest wins", kind: fold.KindWorkRequest,
			events: []senderEv{{1, fold.TAccept, "beta", ""}, {2, fold.TBlock, "beta", ""}, {3, fold.TUnblock, "beta", ""}, {5, fold.TAccept, "gamma", ""}},
			want:   SenderState{Holder: "gamma", HolderSince: at(5)}},
		{name: "a flagged accept is not a take", kind: fold.KindWorkRequest,
			events:  []senderEv{{1, fold.TAcknowledge, "beta", ""}, {2, fold.TAccept, "mallory", ""}},
			flagged: []int{2}},
		{name: "a flagged start does not move the holder", kind: fold.KindWorkRequest,
			events:  []senderEv{{1, fold.TAccept, "beta", ""}, {2, fold.TStart, "mallory", ""}},
			flagged: []int{2},
			want:    SenderState{Holder: "beta", HolderSince: at(1)}},
		{name: "a flagged respond is not an answer", kind: fold.KindWorkRequest,
			events:  []senderEv{{1, fold.TRespond, "beta", ""}},
			flagged: []int{1}},
		{name: "an accept after the first respond does not clear the flag", kind: fold.KindWorkRequest,
			events: []senderEv{{1, fold.TAcknowledge, "beta", ""}, {2, fold.TRespond, "beta", ""}, {3, fold.TAccept, "beta", ""}},
			want:   SenderState{Holder: "beta", HolderSince: at(3), AnsweredWithoutAccept: true}},
		{name: "a flagged respond then accept then respond is clean", kind: fold.KindWorkRequest,
			events:  []senderEv{{1, fold.TRespond, "beta", ""}, {2, fold.TAccept, "beta", ""}, {3, fold.TRespond, "beta", ""}},
			flagged: []int{1},
			want:    SenderState{Holder: "beta", HolderSince: at(2)}},
		{name: "an event on another subject is not this request's lifecycle", kind: fold.KindWorkRequest,
			events: []senderEv{{1, fold.TAccept, "beta", "XS-9"}}},
		{name: "the holder is the canonical system id", kind: fold.KindWorkRequest,
			events: []senderEv{{1, fold.TAccept, "old-beta", ""}},
			canon: func(id string) string {
				if id == "old-beta" {
					return "beta"
				}
				return id
			},
			want: SenderState{Holder: "beta", HolderSince: at(1)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := senderStateOf(senderArtifact(tt.kind, tt.events, tt.flagged...), tt.canon)
			if got != tt.want {
				t.Errorf("senderStateOf = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// TestSenderStateReachesEverySurface closes the loop the reflection gates
// cannot: they prove the fields exist, never that each builder fills them.
func TestSenderStateReachesEverySurface(t *testing.T) {
	t.Parallel()

	fa := senderArtifact(fold.KindWorkRequest, []senderEv{{1, fold.TAccept, "beta", ""}, {2, fold.TStart, "beta", ""}})
	fa.SpaceID = "axon"
	fa.Result.State = fold.StateInProgress

	item := toItem(fa, nil, false, false)
	if item.Holder != "beta" || !item.HolderSince.Equal(at(2)) || item.AnsweredWithoutAccept {
		t.Errorf("toItem sender facts = (%q, %v, %v), want (beta, %v, false)", item.Holder, item.HolderSince, item.AnsweredWithoutAccept, at(2))
	}

	open := buildOpenItems([]foldedArtifact{fa}, byArtifactID([]foldedArtifact{fa}), space.Manifest{}, "sender")
	if len(open) != 1 {
		t.Fatalf("open items = %d, want 1", len(open))
	}
	if open[0].Holder != "beta" || !open[0].HolderSince.Equal(at(2)) {
		t.Errorf("OpenItem sender facts = (%q, %v), want (beta, %v)", open[0].Holder, open[0].HolderSince, at(2))
	}
}

func TestHolderPhrase(t *testing.T) {
	t.Parallel()

	since := at(2)
	tests := []struct {
		name string
		in   SenderFacts
		want string
	}{
		{"submitted", SenderFacts{Type: "work_request", State: "submitted"}, "not seen"},
		{"acknowledged names who saw it", SenderFacts{Type: "work_request", State: "acknowledged", StateBy: "beta"}, "seen by beta, not taken"},
		{"accepted", SenderFacts{Type: "work_request", State: "accepted", SenderState: SenderState{Holder: "beta", HolderSince: since}}, "taken by beta since 2026-12-07T09:02:00Z"},
		{"in progress is a report", SenderFacts{Type: "work_request", State: "in_progress", SenderState: SenderState{Holder: "beta", HolderSince: since}}, "start reported by beta at 2026-12-07T09:02:00Z"},
		{"responded", SenderFacts{Type: "work_request", State: "responded", StateBy: "beta", SenderState: SenderState{Holder: "beta", HolderSince: since}}, "answered by beta"},
		{"responded without accept", SenderFacts{Type: "work_request", State: "responded", StateBy: "beta", SenderState: SenderState{AnsweredWithoutAccept: true}}, "answered by beta (answered without accept)"},
		{"blocked keeps the holder", SenderFacts{Type: "work_request", State: "blocked", SenderState: SenderState{Holder: "beta", HolderSince: since}}, "held by beta since 2026-12-07T09:02:00Z"},
		{"a decision has no holder to name", SenderFacts{Type: "decision", State: "submitted"}, ""},
		{"blocked with no holder says nothing", SenderFacts{Type: "work_request", State: "blocked"}, ""},
		{"declined names no holder", SenderFacts{Type: "work_request", State: "declined", SenderState: SenderState{Holder: "beta", HolderSince: since}}, ""},
		{"closed names no holder", SenderFacts{Type: "work_request", State: "closed", SenderState: SenderState{Holder: "beta", HolderSince: since}}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := HolderPhrase(tt.in); got != tt.want {
				t.Errorf("HolderPhrase = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestNextMovePhrase(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		waiting  []string
		expected string
		want     string
	}{
		{"mine to verify", []string{"sender"}, "verify", "yours: verify"},
		{"theirs to respond", []string{"beta"}, "respond", "theirs: respond"},
		{"nothing owed", nil, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := NextMovePhrase(tt.waiting, tt.expected, "sender"); got != tt.want {
				t.Errorf("NextMovePhrase = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestSenderStateReadsEventsInFoldOrder: the fold sorts by (CommitSeq, ULID),
// not by slice position, so a holder or a flag read from slice order could
// disagree with the state the fold reached.
func TestSenderStateReadsEventsInFoldOrder(t *testing.T) {
	t.Parallel()

	fa := senderArtifact(fold.KindWorkRequest, []senderEv{
		{3, fold.TAccept, "gamma", ""}, // later by ULID, listed first
		{1, fold.TAccept, "beta", ""},
	})
	if got := senderStateOf(fa, nil); got.Holder != "gamma" || !got.HolderSince.Equal(at(3)) {
		t.Errorf("holder = (%q, %v), want (gamma, %v): the latest accept in FOLD order wins, not the last in the slice", got.Holder, got.HolderSince, at(3))
	}

	fa = senderArtifact(fold.KindWorkRequest, []senderEv{
		{2, fold.TRespond, "beta", ""}, // listed before the accept it follows
		{1, fold.TAccept, "beta", ""},
	})
	if got := senderStateOf(fa, nil); got.AnsweredWithoutAccept {
		t.Error("AnsweredWithoutAccept = true, want false: the accept precedes the respond in fold order")
	}

	fa = senderArtifact(fold.KindWorkRequest, []senderEv{{2, fold.TAccept, "beta", ""}, {1, fold.TAccept, "beta", ""}})
	fa.Events[0].CommitSeq, fa.Events[1].CommitSeq = 1, 2
	if got := senderStateOf(fa, nil); !got.HolderSince.Equal(at(1)) {
		t.Errorf("HolderSince = %v, want %v: CommitSeq outranks ULID", got.HolderSince, at(1))
	}
}

// TestSenderStateFromARealMirror runs the producer for real: events written
// under a plain previous id of a participant are read back through
// buildIndex, folded, and projected by toItem with the space manifest's
// canonicaliser. The unit table above proves the function; this proves the
// seam (raw Events, canonical Holder, the fold's own flags) it sits in.
func TestSenderStateFromARealMirror(t *testing.T) {
	t.Parallel()

	fx := newFixtureSpace(t, fixtureParticipant{System: "sender"}, fixtureParticipant{System: "beta", PreviousIDs: []string{"bravo"}})
	base := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	actor := func(system string) map[string]any {
		return map[string]any{"kind": "agent", "name": system + "-bot", "system": system}
	}
	// section is where the event file lives (the participant's own directory);
	// system is what the actor wrote as its id, which may be a previous one.
	event := func(n int, id, transition, section, system string, min int) {
		fx.commitEvent(section, fxULID(n), map[string]any{
			"subject": id, "transition": transition, "actor": actor(system), "at": fxAt(base.Add(time.Duration(min) * time.Minute)),
		})
	}
	taken := senderWorkRequest(fx, "XW-sender-taken", base)
	event(1, taken, "submit", "sender", "sender", 0)
	event(2, taken, "acknowledge", "beta", "bravo", 1)
	event(3, taken, "accept", "beta", "bravo", 2)
	event(4, taken, "start", "beta", "bravo", 3)
	answered := senderWorkRequest(fx, "XW-sender-answered", base)
	event(5, answered, "submit", "sender", "sender", 0)
	event(6, answered, "acknowledge", "beta", "beta", 4)
	event(7, answered, "respond", "beta", "beta", 5)

	manifest := mustManifest(t, fx)
	idx, _, err := buildIndex(context.Background(), "sp1", fx.dir, "sender", manifest)
	if err != nil {
		t.Fatalf("buildIndex: %v", err)
	}

	got := toItem(findArtifact(t, idx, taken), manifest.CanonicalSystem, false, false)
	if got.State != string(fold.StateInProgress) {
		t.Fatalf("state = %q, want in_progress (fixture precondition)", got.State)
	}
	if got.Holder != "beta" || !got.HolderSince.Equal(base.Add(3*time.Minute)) || got.AnsweredWithoutAccept {
		t.Errorf("taken: (holder, since, flag) = (%q, %v, %v), want (beta, %v, false)", got.Holder, got.HolderSince, got.AnsweredWithoutAccept, base.Add(3*time.Minute))
	}

	got = toItem(findArtifact(t, idx, answered), manifest.CanonicalSystem, false, false)
	if got.State != string(fold.StateResponded) {
		t.Fatalf("state = %q, want responded (fixture precondition)", got.State)
	}
	if got.Holder != "" || !got.AnsweredWithoutAccept {
		t.Errorf("answered: (holder, flag) = (%q, %v), want (\"\", true)", got.Holder, got.AnsweredWithoutAccept)
	}
}

// senderWorkRequest commits a work request from "sender" to "beta" and returns its id.
func senderWorkRequest(f *fixtureSpace, id string, at time.Time) string {
	f.t.Helper()
	fields := wr(id, id, "sender", []string{"beta"}, "p2", false)
	fields["created"] = fxAt(at)
	f.commitArtifact("sender/exchanges/"+id+".md", fields, "do the thing")
	return id
}
