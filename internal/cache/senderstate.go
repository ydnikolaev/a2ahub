package cache

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ydnikolaev/a2ahub/internal/fold"
)

// SenderState is the sender-facing answer to "who has my request, since when":
// three facts derived from a document's committed events, in one place, for
// every surface that shows an exchange to the system that opened it
// (federation-2026-12 P2). The next move is NOT here — it is the pendency
// verdict's own WaitingOn/ExpectedTransition, carried beside these (AC4: no
// second rule for whose move it is).
type SenderState struct {
	// Holder is the canonical system of the actor of the latest `accept` or
	// `start` event; empty when nobody has taken the request. It names the
	// last taker, not the last actor, so it survives `responded` and `blocked`.
	Holder string
	// HolderSince is the `at` of that same event.
	HolderSince time.Time
	// AnsweredWithoutAccept is true for a work request that has a `respond`
	// event with no `accept` before it. A question may go straight to
	// responded and `start` is optional granularity (03-domain.md:139-140),
	// so neither is ever flagged.
	AnsweredWithoutAccept bool
}

// senderStateOf derives SenderState from fa's committed events. canon maps a
// raw actor system to its current id (space.Manifest.CanonicalSystem): the
// fold runs on canonicalised events but foldedArtifact.Events is stored as
// written, so the holder is canonicalised here to match state_by.
//
// An event the fold flagged (illegal-transition, unauthorized-actor,
// state-claim-mismatch) stays in history but moved nothing, so it is neither
// a take nor an answer. Events are read in the order the fold applied them
// (CommitSeq, then ULID). Only events whose subject is the
// artifact itself count: a response's own verify/dispute events ride in the
// same slice and are not the request's lifecycle.
func senderStateOf(fa foldedArtifact, canon func(string) string) SenderState {
	flagged := make(map[string]bool, len(fa.Result.Flags))
	for _, f := range fa.Result.Flags {
		flagged[f.EventULID] = true
	}
	// The fold applies events sorted by (CommitSeq, ULID) — foldWithReceiptEvidence
	// — while fa.Events is stored in gather order. "Latest" and "before" must
	// mean what the fold meant, so sort a copy the same way.
	events := slices.Clone(fa.Events)
	slices.SortFunc(events, func(a, b fold.Event) int {
		if c := cmp.Compare(a.CommitSeq, b.CommitSeq); c != 0 {
			return c
		}
		return strings.Compare(a.ULID, b.ULID)
	})
	var out SenderState
	accepted, responded := false, false
	for _, ev := range events {
		if ev.Subject != fa.Env.ID || flagged[ev.ULID] {
			continue
		}
		switch ev.Transition {
		case fold.TAccept, fold.TStart:
			out.Holder = ev.Actor.System
			if canon != nil {
				out.Holder = canon(out.Holder)
			}
			out.HolderSince = fa.EventAt[ev.ULID]
			if ev.Transition == fold.TAccept {
				accepted = true
			}
		case fold.TRespond:
			if !accepted && !responded {
				out.AnsweredWithoutAccept = fa.kind() == fold.KindWorkRequest
			}
			responded = true
		}
	}
	return out
}

// SenderFacts is what HolderPhrase needs; Item, OpenItem and ShowResult each
// project into it, so the wording lives here once and no surface re-derives it.
type SenderFacts struct {
	Type    fold.Kind
	State   string
	StateBy string
	SenderState
}

// HolderPhrase is the one-line sender-facing reading of an exchange:
//
//	submitted      "not seen"
//	acknowledged   "seen by X, not taken"            (acknowledge is seen, not taken)
//	accepted       "taken by X since T"
//	in_progress    "start reported by X at T"        (a report, not live presence, D-033)
//	responded      "answered by X", plus " (answered without accept)" when flagged
//
// Any other kind, and any other state without a holder, reads ""; any other
// state with a holder reads "held by X since T"; without one it is
// empty, because no sender-facing claim is honest there.
func HolderPhrase(f SenderFacts) string {
	// Only the two exchange kinds a sender opens and a target takes; a decision
	// or a response has no holder to name.
	if f.Type != fold.KindWorkRequest && f.Type != fold.KindQuestion {
		return ""
	}
	switch fold.State(f.State) {
	case fold.StateSubmitted:
		return "not seen"
	case fold.StateAcknowledged:
		if f.StateBy == "" {
			return "seen, not taken"
		}
		return "seen by " + f.StateBy + ", not taken"
	case fold.StateAccepted:
		return "taken by " + f.Holder + phraseTime(" since ", f.HolderSince)
	case fold.StateInProgress:
		return "start reported by " + f.Holder + phraseTime(" at ", f.HolderSince)
	case fold.StateResponded:
		out := "answered"
		if f.StateBy != "" {
			out += " by " + f.StateBy
		}
		if f.AnsweredWithoutAccept {
			out += " (answered without accept)"
		}
		return out
	case fold.StateBlocked:
		// A blocked request is still held: the block is the holder's report.
		// Every other state (declined, closed, withdrawn, superseded, ...) has
		// no holder to name, whoever accepted it once.
		if f.Holder != "" {
			return "held by " + f.Holder + phraseTime(" since ", f.HolderSince)
		}
	}
	return ""
}

func phraseTime(sep string, t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return sep + t.UTC().Format(time.RFC3339)
}

// NextMovePhrase renders the pendency verdict's own owner list and expected
// transition as "yours: verify" or "theirs: respond"; "" when nothing is
// owed. It reads the verdict, never recomputes it (AC4): own is this system's
// id, the same one the verdict's owners were resolved against.
func NextMovePhrase(waitingOn []string, expected, own string) string {
	if len(waitingOn) == 0 || expected == "" {
		return ""
	}
	who := "theirs"
	if slices.Contains(waitingOn, own) {
		who = "yours"
	}
	return fmt.Sprintf("%s: %s", who, strings.TrimSpace(expected))
}

// Facts projects the item into SenderFacts.
func (it Item) Facts() SenderFacts {
	return SenderFacts{Type: fold.Kind(it.Type), State: it.State, StateBy: it.StateBy,
		SenderState: SenderState{Holder: it.Holder, HolderSince: it.HolderSince, AnsweredWithoutAccept: it.AnsweredWithoutAccept}}
}

// Facts projects the open item into SenderFacts.
func (o OpenItem) Facts() SenderFacts {
	return SenderFacts{Type: fold.Kind(o.Type), State: o.State, StateBy: o.StateBy,
		SenderState: SenderState{Holder: o.Holder, HolderSince: o.HolderSince, AnsweredWithoutAccept: o.AnsweredWithoutAccept}}
}

// Facts projects the show result into SenderFacts.
func (r ShowResult) Facts() SenderFacts {
	return SenderFacts{Type: fold.Kind(r.Type), State: r.State, StateBy: r.StateBy,
		SenderState: SenderState{Holder: r.Holder, HolderSince: r.HolderSince, AnsweredWithoutAccept: r.AnsweredWithoutAccept}}
}
