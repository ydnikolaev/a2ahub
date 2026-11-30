package space

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestPreviousSpaceIDsReadsOnlyWellFormedEntries(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		yaml string
		want []string
	}{
		{name: "absent", yaml: "schema: space/v1\nspace: b\nparticipants: []\n", want: nil},
		{name: "a block list", yaml: "space: b\nprevious_ids:\n  - a\n  - older\n", want: []string{"a", "older"}},
		{name: "a flow list", yaml: "space: b\nprevious_ids: [a]\n", want: []string{"a"}},
		{name: "a scalar is not a list", yaml: "space: b\nprevious_ids: a\n", want: nil},
		{name: "a mapping is not a list", yaml: "space: b\nprevious_ids: {a: 1}\n", want: nil},
		{name: "non-string and empty entries are skipped", yaml: "space: b\nprevious_ids: [a, 7, \"\", [x]]\n", want: []string{"a"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m, err := ParseManifest([]byte(tc.yaml))
			if err != nil {
				t.Fatalf("ParseManifest: %v", err)
			}
			if got := m.PreviousSpaceIDs(); !slices.Equal(got, tc.want) {
				t.Fatalf("PreviousSpaceIDs() = %v, want %v", got, tc.want)
			}
			for _, id := range tc.want {
				if !m.HasPreviousSpaceID(id) {
					t.Fatalf("HasPreviousSpaceID(%q) = false, want true", id)
				}
			}
			if m.HasPreviousSpaceID("never-listed") {
				t.Fatal("HasPreviousSpaceID(never-listed) = true, want false")
			}
		})
	}
}

func TestResolveConnectedSpace(t *testing.T) {
	t.Parallel()
	cfg := ProjectConfig{Spaces: []Ref{{ID: "new", RepoURL: "r1"}, {ID: "other", RepoURL: "r2"}}}
	previousOf := func(by map[string][]string) func(Ref) []string {
		return func(r Ref) []string { return by[r.ID] }
	}

	t.Run("an exact config id wins without asking the mirror", func(t *testing.T) {
		t.Parallel()
		ref, ok := ResolveConnectedSpace(cfg, "other", func(Ref) []string {
			t.Fatal("the mirror was read for an exact match")
			return nil
		})
		if !ok || ref.RepoURL != "r2" {
			t.Fatalf("got %+v, %v, want the exact ref", ref, ok)
		}
	})
	t.Run("a previous id resolves to the renamed ref", func(t *testing.T) {
		t.Parallel()
		ref, ok := ResolveConnectedSpace(cfg, "old", previousOf(map[string][]string{"new": {"old"}}))
		if !ok || ref.ID != "new" {
			t.Fatalf("got %+v, %v, want the ref now named new", ref, ok)
		}
	})
	t.Run("an exact match beats an alias claimed by another ref", func(t *testing.T) {
		t.Parallel()
		ref, ok := ResolveConnectedSpace(cfg, "other", previousOf(map[string][]string{"new": {"other"}}))
		if !ok || ref.ID != "other" {
			t.Fatalf("got %+v, %v, want the exact ref", ref, ok)
		}
	})
	t.Run("an alias two refs claim is ambiguous and resolves to nothing", func(t *testing.T) {
		t.Parallel()
		if ref, ok := ResolveConnectedSpace(cfg, "old", previousOf(map[string][]string{"new": {"old"}, "other": {"old"}})); ok {
			t.Fatalf("got %+v, want a miss", ref)
		}
	})
	t.Run("no previous func is exact-only", func(t *testing.T) {
		t.Parallel()
		if _, ok := ResolveConnectedSpace(cfg, "old", nil); ok {
			t.Fatal("resolved an alias with no previous func")
		}
	})
	t.Run("an unknown id and an empty id miss", func(t *testing.T) {
		t.Parallel()
		prev := previousOf(map[string][]string{"new": {"old"}})
		for _, id := range []string{"nope", ""} {
			if ref, ok := ResolveConnectedSpace(cfg, id, prev); ok {
				t.Fatalf("id %q resolved to %+v", id, ref)
			}
		}
	})
}

func TestReadMirrorManifestAndRecordedPreviousIDs(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if _, err := ReadMirrorManifest(dir); err == nil {
		t.Fatal("a mirror with no space.yaml read as a manifest")
	}
	if err := os.WriteFile(filepath.Join(dir, "space.yaml"), []byte("space: b\nprevious_ids:\n  - a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	manifest, err := ReadMirrorManifest(dir)
	if err != nil || !slices.Equal(manifest.PreviousSpaceIDs(), []string{"a"}) {
		t.Fatalf("ReadMirrorManifest = %v, %v; want previous ids [a]", manifest.PreviousSpaceIDs(), err)
	}
	// The resolver consults only what the config entry recorded, never the
	// mirror: an entry with nothing recorded resolves no alias.
	cfg := ProjectConfig{Spaces: []Ref{{ID: "b"}}}
	if _, ok := ResolveConnectedSpace(cfg, "a", RecordedPreviousIDs); ok {
		t.Fatal("an unrecorded previous id resolved")
	}
	cfg.Spaces[0].PreviousIDs = []string{"a"}
	if ref, ok := ResolveConnectedSpace(cfg, "a", RecordedPreviousIDs); !ok || ref.ID != "b" {
		t.Fatalf("a recorded previous id resolved to %+v, %v; want b", ref, ok)
	}
}

// chainedRenameManifest is a space whose participant renamed twice
// (beta -> gamma -> delta) next to one that never did.
const chainedRenameManifest = `schema: space/v1
space: loop
min_binary_version: 0.1.0
participants:
  - {system: axon, org: o, section: axon, owners: [a], status: active, joined: 2026-10-01}
  - system: delta
    org: o
    section: delta
    owners: [b]
    status: active
    joined: 2026-10-02
    previous_ids:
      - beta
      - gamma
`

func TestParticipantPreviousSystemIDsReadsOnlyWellFormedEntries(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		row  string
		want []string
	}{
		{name: "absent", row: "{system: a, status: active}", want: nil},
		{name: "a flow list", row: "{system: a, status: active, previous_ids: [x, y]}", want: []string{"x", "y"}},
		{name: "a scalar is not a list", row: "{system: a, status: active, previous_ids: x}", want: nil},
		{name: "a mapping is not a list", row: "{system: a, status: active, previous_ids: {x: 1}}", want: nil},
		{name: "non-string and empty entries are skipped", row: `{system: a, status: active, previous_ids: [x, 7, "", [z]]}`, want: []string{"x"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// A malformed value must never fail the parse (every read verb parses).
			m, err := ParseManifest([]byte("space: s\nparticipants:\n  - " + tc.row + "\n"))
			if err != nil {
				t.Fatalf("ParseManifest: %v", err)
			}
			if got := m.Participants[0].PreviousSystemIDs(); !slices.Equal(got, tc.want) {
				t.Fatalf("PreviousSystemIDs() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCanonicalSystemFollowsAChainedRename(t *testing.T) {
	t.Parallel()
	m, err := ParseManifest([]byte(chainedRenameManifest))
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	if got := m.Participants[1].PreviousSystemIDs(); !slices.Equal(got, []string{"beta", "gamma"}) {
		t.Fatalf("previous ids = %v, want [beta gamma]", got)
	}
	for id, want := range map[string]string{
		"beta":    "delta", // two renames ago
		"gamma":   "delta", // one rename ago
		"delta":   "delta", // current
		"axon":    "axon",  // never renamed
		"unknown": "unknown",
		"":        "",
	} {
		if got := m.CanonicalSystem(id); got != want {
			t.Errorf("CanonicalSystem(%q) = %q, want %q", id, got, want)
		}
	}
}

func TestOwnsSectionIsTheOwnAndThePreviousSectionsOnly(t *testing.T) {
	t.Parallel()
	m, err := ParseManifest([]byte(chainedRenameManifest))
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	for _, tc := range []struct {
		system, dir string
		want        bool
	}{
		{"delta", "delta", true},
		{"delta", "gamma", true},
		{"delta", "beta", true},
		{"delta", "axon", false},   // another participant's section
		{"axon", "beta", false},    // a previous id of someone else
		{"axon", "axon", true},     // own
		{"gamma", "gamma", true},   // a system owns its own name even when it is no longer listed
		{"gamma", "beta", false},   // a previous id owns nothing: it is not a participant
		{"ghost", "ghost", true},   // unlisted systems own only their own name
		{"ghost", "beta", false},   //
		{"delta", "delta2", false}, // a prefix is not ownership
	} {
		if got := m.OwnsSection(tc.system, tc.dir); got != tc.want {
			t.Errorf("OwnsSection(%q, %q) = %v, want %v", tc.system, tc.dir, got, tc.want)
		}
	}
}
