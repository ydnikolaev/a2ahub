package space

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ydnikolaev/a2ahub/internal/artifact"
	"github.com/ydnikolaev/a2ahub/internal/fold"
)

// PreviousSpaceIDs is the well-formed entries of the manifest's `previous_ids`:
// the ids this space carried before a rename. A value that is not a list reads
// as none, and an entry that is not a string is skipped, so a malformed key can
// never make an id resolve — the validator's verdict on it belongs to the write
// that introduced it (internal/validate), not to this read.
// PreviousSpaceIDs is part of the public package API.
func (m Manifest) PreviousSpaceIDs() []string {
	list, ok := m.PreviousIDs.([]any)
	if !ok {
		return nil
	}
	ids := make([]string, 0, len(list))
	for _, entry := range list {
		if id, ok := entry.(string); ok && id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// HasPreviousSpaceID reports whether id is one of the manifest's previous ids.
func (m Manifest) HasPreviousSpaceID(id string) bool {
	for _, previous := range m.PreviousSpaceIDs() {
		if previous == id {
			return true
		}
	}
	return false
}

// ReadMirrorManifest reads and structurally parses the space.yaml in mirrorDir
// (a bounded read; no schema or policy judgement, as ParseManifest).
// ReadMirrorManifest is part of the public package API.
func ReadMirrorManifest(mirrorDir string) (Manifest, error) {
	raw, err := readBounded(filepath.Join(mirrorDir, "space.yaml"))
	if err != nil {
		return Manifest{}, err
	}
	return ParseManifest(raw)
}

// RecordedPreviousIDs is the lookup ResolveConnectedSpace's callers pass: the
// previous ids the rename heal recorded on the config entry itself.
func RecordedPreviousIDs(ref Ref) []string { return ref.PreviousIDs }

// ResolveConnectedSpace finds the connected space an id names. An exact match
// on a config id wins; otherwise the one connected ref whose mirror manifest
// lists id among its previous ids (the id the space carried before a rename).
// previous answers that second question for one ref and may be nil, which makes
// the lookup exact-only.
//
// It is the one place that decides what a space id names, shared by the CLI's
// submit and write verbs and by the MCP server's per-space resolution (ADR-019:
// a rule both surfaces need lives below both). More than one ref claiming the
// same previous id is ambiguous and resolves to nothing rather than to the
// first.
// ResolveConnectedSpace is part of the public package API.
func ResolveConnectedSpace(cfg ProjectConfig, id string, previous func(Ref) []string) (Ref, bool) {
	for _, ref := range cfg.Spaces {
		if ref.ID == id {
			return ref, true
		}
	}
	if previous == nil || id == "" {
		return Ref{}, false
	}
	var found Ref
	matches := 0
	for _, ref := range cfg.Spaces {
		for _, old := range previous(ref) {
			if old == id {
				found = ref
				matches++
				break
			}
		}
	}
	if matches != 1 {
		return Ref{}, false
	}
	return found, true
}

// PreviousSystemIDs is the well-formed entries of this participant's
// `previous_ids`: the system ids it carried before `a2a space rename-system`.
// A value that is not a list reads as none and an entry that is not a string is
// skipped, so a malformed key can never make an id resolve — the validator's
// verdict on it belongs to the write that introduced it (internal/validate).
// PreviousSystemIDs is part of the public package API.
func (p Participant) PreviousSystemIDs() []string {
	list, ok := p.PreviousIDs.([]any)
	if !ok {
		return nil
	}
	ids := make([]string, 0, len(list))
	for _, entry := range list {
		if id, ok := entry.(string); ok && id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// OwnedPreviousIDs is the previous ids system owns: its participant's
// `previous_ids` as read by PreviousSystemIDs, narrowed to the ids that may still
// name it. An entry is dropped when it is not a valid previous id (artifact.IsValidPreviousID —
// wider than a system id: a hyphen is allowed), is a reserved
// top-level name, repeats an earlier entry, is the participant's own current
// system, or is the CURRENT system of another participant (a later system that
// took the name over owns the section from then on, so the earlier holder's
// claim cannot widen a writer's reach). A system the manifest does not list owns
// none.
//
// It is the one ownership predicate behind every question about a renamed
// system's old sections: OwnsSection, the producer of
// SubmitRequest.WriterPreviousIDs, CanonicalSystem, the V3 path-to-owner mapping
// and the V2 resolvers all read it, so they cannot disagree about which ids a
// system owns (anti-pattern 7: no second copy of the check).
// OwnedPreviousIDs is part of the public package API.
func (m Manifest) OwnedPreviousIDs(system string) []string {
	for _, p := range m.Participants {
		if p.System == system {
			return m.ownedPreviousIDsOf(p)
		}
	}
	return nil
}

func (m Manifest) ownedPreviousIDsOf(p Participant) []string {
	listed := p.PreviousSystemIDs()
	if len(listed) == 0 {
		return nil
	}
	owned := make([]string, 0, len(listed))
	for _, id := range listed {
		switch {
		case !artifact.IsValidPreviousID(id), id == p.System, ReservedTopLevelName(id), slices.Contains(owned, id):
			continue
		case m.holdsSystem(id):
			continue
		}
		owned = append(owned, id)
	}
	return owned
}

// holdsSystem reports whether some participant currently has id as its system.
func (m Manifest) holdsSystem(id string) bool {
	for _, p := range m.Participants {
		if p.System == id {
			return true
		}
	}
	return false
}

// ParticipantFor is the participant an id names: the one whose own `system` is
// id, else the one that owns id as a previous id. ok is false when no
// participant carries it. It is the lookup behind CanonicalSystem and the V2
// addressee resolvers, so an address by an old id reaches the same participant,
// with the same membership status, as one by the new id.
// ParticipantFor is part of the public package API.
func (m Manifest) ParticipantFor(id string) (Participant, bool) {
	for _, p := range m.Participants {
		if p.System == id {
			return p, true
		}
	}
	for _, p := range m.Participants {
		if slices.Contains(m.ownedPreviousIDsOf(p), id) {
			return p, true
		}
	}
	return Participant{}, false
}

// CanonicalSystem is the current system id an id names: the participant whose
// own `system` is id, or who owns it as a previous id. An id no participant
// carries is returned unchanged, so an unknown address stays what it was and a
// caller never invents a system. The manifest's own validation (no id is two
// participants' at once) is what makes the answer unique; on a manifest that
// breaks it the first listed participant wins, which only a malformed document
// reaches.
// CanonicalSystem is part of the public package API.
func (m Manifest) CanonicalSystem(id string) string {
	if p, ok := m.ParticipantFor(id); ok {
		return p.System
	}
	return id
}

// CanonicalAddressees is to with every id mapped to the participant that holds
// it now (CanonicalSystem). The input is never mutated; nil stays nil.
// CanonicalAddressees is part of the public package API.
func (m Manifest) CanonicalAddressees(to []string) []string {
	if to == nil {
		return nil
	}
	out := make([]string, len(to))
	for i, id := range to {
		out[i] = m.CanonicalSystem(id)
	}
	return out
}

// CanonicalEnvelope is env with its `from`, `to` and required approvers mapped to current ids. The
// fold compares an actor against these, so a document written before a rename
// folds as if it had been addressed to the participant that holds the id now;
// the fold itself stays pure and is handed this as data.
// CanonicalEnvelope is part of the public package API.
func (m Manifest) CanonicalEnvelope(env fold.Envelope) fold.Envelope {
	env.From = m.CanonicalSystem(env.From)
	env.To = m.CanonicalAddressees(env.To)
	env.RequiredApprovers = m.CanonicalAddressees(env.RequiredApprovers)
	return env
}

// CanonicalEvents is evs with each actor's system mapped to its current id; the
// input slice is never mutated. CanonicalEvents is part of the public package
// API.
func (m Manifest) CanonicalEvents(evs []fold.Event) []fold.Event {
	out := make([]fold.Event, len(evs))
	for i, ev := range evs {
		ev.Actor.System = m.CanonicalSystem(ev.Actor.System)
		out[i] = ev
	}
	return out
}

// ArtifactSection is the section directory a new version of the artifact whose
// id names idSystem is written under by writer: the id's own system when writer
// owns that section (its current id or one of its previous ids, OwnsSection),
// else writer's own section. A pre-rename artifact keeps its id and its
// directory, so its next version lands beside it, while an id minted under the
// current id lands in the current section. ArtifactSection is part of the
// public package API.
func (m Manifest) ArtifactSection(writer, idSystem string) string {
	if m.OwnsSection(writer, idSystem) {
		return idSystem
	}
	return writer
}

// HasPreviousSystemIDs reports whether any participant of m carries a previous
// system id, i.e. whether CanonicalSystem can map anything. Readers that
// canonicalise every document use it to skip the pass in the common case.
// HasPreviousSystemIDs is part of the public package API.
func (m Manifest) HasPreviousSystemIDs() bool {
	for _, p := range m.Participants {
		if len(p.PreviousSystemIDs()) > 0 {
			return true
		}
	}
	return false
}

// ResolveSystem answers validate.Resolver.System for this manifest: whether id
// names a participant (by its current id or one it owns as a previous id) and
// whether that participant has left. It is the one implementation behind the CLI
// and MCP resolvers (ADR-019: a rule both surfaces need lives below both), so an
// address by an old id gets exactly the verdict an address by the new id does.
// ResolveSystem is part of the public package API.
func (m Manifest) ResolveSystem(id string) (member, left bool) {
	p, ok := m.ParticipantFor(id)
	if !ok {
		return false, false
	}
	return true, p.Status == fold.MembershipLeft
}

// MembershipView is the fold.MembershipView of this manifest: left for a
// participant that has left, member for any other listed one, unknown for an id
// no participant carries. It resolves a previous id to its participant, so the
// events a system wrote before it was renamed fold under the membership of the
// system it is now; the fold itself stays pure and is handed this as data.
// MembershipView is part of the public package API.
func (m Manifest) MembershipView(id string) fold.MembershipStatus {
	p, ok := m.ParticipantFor(id)
	switch {
	case !ok:
		return fold.MembershipUnknown
	case p.Status == fold.MembershipLeft:
		return fold.MembershipLeft
	default:
		return fold.MembershipMember
	}
}

// OwnsSection reports whether system owns the section directory dir: its own
// (dir == system) or one of its previous ids' — the sections it wrote under
// before a rename, which keep their path (`a2a space rename-system` moves no
// artifact). A system the manifest does not list owns only the directory named
// like itself.
// OwnsSection is part of the public package API.
func (m Manifest) OwnsSection(system, dir string) bool {
	return dir == system || slices.Contains(m.OwnedPreviousIDs(system), dir)
}

// PathOwner is what PathSectionOwner found for a space-relative path.
// PathOwner is part of the public package API.
type PathOwner struct {
	// System is the participant's CURRENT system id.
	System string
	// Status is that participant's membership status.
	Status fold.MembershipStatus
}

// PathSectionOwner maps a space-relative path to the participant whose section
// holds it: the participant's own `section`, or the section of one of its
// OwnedPreviousIDs. ok is false when the path is under no participant's section
// (a space-level path or an unknown top-level name) and when two different
// participants claim it, so an ambiguous map grants nothing. The participant is
// returned whatever its status: whether a left participant's section may be
// written is the caller's verdict, not this lookup's.
// PathSectionOwner is part of the public package API.
func (m Manifest) PathSectionOwner(path string) (PathOwner, bool) {
	var found PathOwner
	claimed := false
	for _, p := range m.Participants {
		sections := append([]string{strings.TrimSuffix(p.Section, "/")}, m.ownedPreviousIDsOf(p)...)
		for _, section := range sections {
			if section == "" || (path != section && !strings.HasPrefix(path, section+"/")) {
				continue
			}
			if claimed && found.System != p.System {
				return PathOwner{}, false
			}
			found, claimed = PathOwner{System: p.System, Status: p.Status}, true
		}
	}
	return found, claimed
}

// reservedTopLevelNames are the top-level names a space template ships and the
// funnel treats as infrastructure or shared: no system may own one as its
// section, so none is a legal system id or previous id. A test in internal/cli
// holds this list equal to the embedded template's own top level.
var reservedTopLevelNames = []string{
	".github", "BRANCH-PROTECTION.md", "CODEOWNERS", "README.md", "decisions", "space.yaml", "vendored",
}

// ReservedTopLevelName reports whether id names a top-level entry the space
// template reserves (a section directory with that name would collide with
// shared space content), or any path the funnel admits as space infrastructure.
// ReservedTopLevelName is part of the public package API.
func ReservedTopLevelName(id string) bool {
	return slices.Contains(reservedTopLevelNames, id) || spaceInfraOK(id) || spaceInfraOK(id+"/x")
}

// ValidateWriterPreviousIDs refuses a previous-id set the section guard must not
// widen the writer's reach with: an entry that is not a valid previous id (hyphen
// allowed, see artifact.IsValidPreviousID), the writer's
// own id, a duplicate, or a reserved top-level name. It is the one check behind
// the prepared write, its journal and a recovered record.
// ValidateWriterPreviousIDs is part of the public package API.
func ValidateWriterPreviousIDs(system string, ids []string) error {
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		switch {
		case !artifact.IsValidPreviousID(id):
			return fmt.Errorf("writer previous id %q is not a valid previous id", id)
		case id == system:
			return fmt.Errorf("writer previous id %q is the writer's own id", id)
		case ReservedTopLevelName(id):
			return fmt.Errorf("writer previous id %q is a reserved top-level name", id)
		}
		if _, dup := seen[id]; dup {
			return fmt.Errorf("writer previous id %q is listed twice", id)
		}
		seen[id] = struct{}{}
	}
	return nil
}
