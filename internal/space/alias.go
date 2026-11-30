package space

import (
	"fmt"
	"path/filepath"
	"slices"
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

// CanonicalSystem is the current system id an id names: the participant whose
// own `system` is id, or whose previous ids list it. An id no participant
// carries is returned unchanged, so an unknown address stays what it was and
// a caller never invents a system. The manifest's own validation (no id is two
// participants' at once) is what makes the answer unique; on a manifest that
// breaks it the first listed participant wins, which only a malformed document
// reaches.
// CanonicalSystem is part of the public package API.
func (m Manifest) CanonicalSystem(id string) string {
	for _, p := range m.Participants {
		if p.System == id {
			return p.System
		}
	}
	for _, p := range m.Participants {
		if slices.Contains(p.PreviousSystemIDs(), id) {
			return p.System
		}
	}
	return id
}

// OwnsSection reports whether system owns the section directory dir: its own
// (dir == system) or one of its previous ids' — the sections it wrote under
// before a rename, which keep their path (`a2a space rename-system` moves no
// artifact). A system the manifest does not list owns only the directory named
// like itself.
// OwnsSection is part of the public package API.
func (m Manifest) OwnsSection(system, dir string) bool {
	if dir == system {
		return true
	}
	for _, p := range m.Participants {
		if p.System == system {
			return slices.Contains(p.PreviousSystemIDs(), dir)
		}
	}
	return false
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
// widen the writer's reach with: an entry that is not a system id, the writer's
// own id, a duplicate, or a reserved top-level name. It is the one check behind
// the prepared write, its journal and a recovered record.
// ValidateWriterPreviousIDs is part of the public package API.
func ValidateWriterPreviousIDs(system string, ids []string) error {
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		switch {
		case !validSystemID(id):
			return fmt.Errorf("writer previous id %q is not a system id", id)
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
