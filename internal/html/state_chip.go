package html

import (
	"slices"
	"strings"
	"time"

	"github.com/ydnikolaev/a2ahub/internal/cache"
	"github.com/ydnikolaev/a2ahub/internal/fold"
)

// The dashboard is bilingual, so the sender-visible phrases are composed here
// in both locales from the carried facts, the way attentionSentence is
// (federation-2026-12 P3). cache.HolderPhrase and cache.NextMovePhrase stay
// the English reference: TestStateChipEnglishEqualsCacheHolderPhrase pins the
// EN half to them byte for byte, so the wording cannot drift from P2's.

// stateChipText composes the chip over one exchange's carried facts. The
// phrase is state-gated exactly as cache.HolderPhrase gates it (only a work
// request or a question, and only the states that make an honest claim) and
// is never gated on a holder being known.
func stateChipText(f cache.SenderFacts) LocalizedText {
	if f.Type != fold.KindWorkRequest && f.Type != fold.KindQuestion {
		return LocalizedText{}
	}
	switch fold.State(f.State) {
	case fold.StateSubmitted:
		return LocalizedText{EN: "not seen", RU: "не просмотрено"}
	case fold.StateAcknowledged:
		if f.StateBy == "" {
			return LocalizedText{EN: "seen, not taken", RU: "просмотрено, не взято в работу"}
		}
		return LocalizedText{
			EN: "seen by " + f.StateBy + ", not taken",
			RU: "просмотрено: " + f.StateBy + ", не взято в работу",
		}
	case fold.StateAccepted:
		return LocalizedText{
			EN: "taken by " + f.Holder + chipTime(" since ", f.HolderSince),
			RU: "взято в работу: " + f.Holder + chipTime(" с ", f.HolderSince),
		}
	case fold.StateInProgress:
		return LocalizedText{
			EN: "start reported by " + f.Holder + chipTime(" at ", f.HolderSince),
			RU: "о старте сообщил " + f.Holder + chipTime(" в ", f.HolderSince),
		}
	case fold.StateResponded:
		en, ru := "answered", "отвечено"
		if f.StateBy != "" {
			en += " by " + f.StateBy
			ru += ": " + f.StateBy
		}
		if f.AnsweredWithoutAccept {
			en += " (answered without accept)"
			ru += " (без принятия в работу)"
		}
		return LocalizedText{EN: en, RU: ru}
	case fold.StateBlocked:
		// A blocked request is still held: the block is the holder's report.
		if f.Holder != "" {
			return LocalizedText{
				EN: "held by " + f.Holder + chipTime(" since ", f.HolderSince),
				RU: "удерживает " + f.Holder + chipTime(" с ", f.HolderSince),
			}
		}
	}
	return LocalizedText{}
}

// answeredNote is the flag's own pill text, set only where the chip does not
// already carry the flag: the chip says it while the state is `responded`,
// and the fact must not vanish once the request is verified or closed.
func answeredNote(f cache.SenderFacts) LocalizedText {
	if !f.AnsweredWithoutAccept || fold.State(f.State) == fold.StateResponded {
		return LocalizedText{}
	}
	return LocalizedText{EN: "answered without accept", RU: "отвечено без принятия"}
}

// nextMoveText renders the pendency verdict's own owner list and expected
// transition as "yours: verify" / "theirs: respond"; empty when nothing is
// owed. It reads the verdict, never recomputes it. The transition name is the
// protocol's own word and stays as carried in both locales.
func nextMoveText(waitingOn []string, expected, own string) LocalizedText {
	if len(waitingOn) == 0 || expected == "" {
		return LocalizedText{}
	}
	move := strings.TrimSpace(expected)
	if slices.Contains(waitingOn, own) {
		return LocalizedText{EN: "yours: " + move, RU: "ваш ход: " + move}
	}
	return LocalizedText{EN: "theirs: " + move, RU: "чужой ход: " + move}
}

func chipTime(sep string, t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return sep + t.UTC().Format(time.RFC3339)
}
