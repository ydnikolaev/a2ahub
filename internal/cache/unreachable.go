package cache

import (
	"context"
	"sort"

	"github.com/ydnikolaev/a2ahub/internal/fold"
)

// The Unreachable* vocabulary names why an open request's addressee reaches no
// inbox — fixed, short strings, for the same reason the SkipReason* ones are:
// `a2a doctor` prints them and an agent reads them.
const (
	// UnreachableUnknownID: no participant carries the address, neither as its
	// current system nor as a previous id it owns.
	UnreachableUnknownID = "unknown id"

	// UnreachableParticipantLeft: the address names a participant that has left
	// the space, so nobody reads that inbox any more.
	UnreachableParticipantLeft = "participant left"
)

// UnreachableAddressee is one `to` entry of an open artifact that reaches no
// inbox. Address is the id as the index holds it: a previous id that a
// participant owns has already been mapped to that participant, so what is left
// here is exactly an id the manifest cannot resolve.
type UnreachableAddressee struct {
	SpaceID    string `json:"space"`
	ArtifactID string `json:"artifact"`
	Address    string `json:"address"`
	Reason     string `json:"reason"`
}

// UnreachableAddressees reports, for every connected space, each open
// (non-terminal) artifact whose `to` names a system the space's manifest does
// not resolve to a listed, present participant. The broadcast `all` addresses
// everyone and is never reported.
//
// It judges with space.Manifest.ResolveSystem, the predicate behind REF-006 at
// submit, so the doctor row built on it and the refusal a sender would meet
// cannot disagree about who is addressable. It is a pure read over the same
// Store.index every read verb shares: no cursor, no write. Rows are ordered by
// space, then artifact id, then address, because they feed CLI output.
//
// Why this exists: a participant renamed away from a hyphenated id once lost
// every request addressed to its old id — the request stayed open, in no
// inbox, and nothing said so. A request nobody can receive is the one fact a
// shared record must not leave silent.
func (s *Store) UnreachableAddressees(ctx context.Context) ([]UnreachableAddressee, error) {
	bySpace, _, err := s.index(ctx)
	if err != nil {
		return nil, err
	}
	var out []UnreachableAddressee
	for _, sm := range s.spaceMirrorsSnapshot() {
		for _, fa := range bySpace[sm.SpaceID] {
			if !addresseeOwesAMove(fa.kind()) || fold.Terminal(fa.kind(), fa.Result.State) {
				continue
			}
			for _, address := range normalizeTo(fa.Env.To) {
				if address == "all" {
					continue
				}
				member, left := sm.Manifest.ResolveSystem(address)
				reason := ""
				switch {
				case !member:
					reason = UnreachableUnknownID
				case left:
					reason = UnreachableParticipantLeft
				default:
					continue
				}
				out = append(out, UnreachableAddressee{SpaceID: sm.SpaceID, ArtifactID: fa.Env.ID, Address: address, Reason: reason})
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.SpaceID != b.SpaceID {
			return a.SpaceID < b.SpaceID
		}
		if a.ArtifactID != b.ArtifactID {
			return a.ArtifactID < b.ArtifactID
		}
		return a.Address < b.Address
	})
	return out, nil
}

// addresseeOwesAMove reports whether a kind's `to:` names who must move next.
// For a request (work request, question, requirement, handoff) an addressee
// nobody resolves means the request waits on no one: that is the loss this
// check exists to surface. For a contract, announcement, decision or response,
// `to:` is a courtesy snapshot (addressedToMe in inbox.go unions it with the
// live registry), so an unresolved entry there loses no work and would only be
// noise on a long-lived space.
func addresseeOwesAMove(k fold.Kind) bool {
	switch k {
	case fold.KindWorkRequest, fold.KindQuestion, fold.KindRequirement, fold.KindHandoff:
		return true
	}
	return false
}
