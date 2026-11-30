package space

import "path/filepath"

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

// MirrorPreviousIDs reads the `previous_ids` of the space.yaml in mirrorDir. A
// mirror that is absent, unreadable or unparseable has none: an alias lookup
// that cannot be answered is a miss, and the caller's own "not connected"
// refusal then names the id.
func MirrorPreviousIDs(mirrorDir string) []string {
	manifest, err := ReadMirrorManifest(mirrorDir)
	if err != nil {
		return nil
	}
	return manifest.PreviousSpaceIDs()
}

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
