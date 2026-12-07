package cache

import (
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/fold"
	"github.com/ydnikolaev/a2ahub/internal/space"
)

const renamedMirrorManifest = `schema: space/v1
space: getvisa
min_binary_version: 0.1.0
participants:
  - system: axon
    org: yura
    section: axon/
    owners: [ydnikolaev]
    status: active
    joined: 2026-07-28
  - system: gamma
    org: gamma
    section: gamma/
    owners: [misha-gh]
    status: active
    joined: 2026-07-28
    previous_ids: [beta]
vendored: []
`

// TestRegisteredConsumersReadAParticipantsCurrentSectionOnly: a rename moves
// consumes.yaml with the id (spec 06 §11 ruling), so a registry left under the
// previous id is history and must not count a second time — nor stand in for the
// current one. The consumer is named by the participant that holds the section.
func TestRegisteredConsumersReadAParticipantsCurrentSectionOnly(t *testing.T) {
	t.Parallel()

	t.Run("a stale registry under the previous id is history", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		rcWriteFile(t, dir, "space.yaml", renamedMirrorManifest)
		rcWriteConsumesYAML(t, dir, "beta", "XC-axon-widget", 1) // beta/consumes.yaml, left behind
		got, err := FindRegisteredConsumers(dir, "XC-axon-widget", renamedManifestForTest(t))
		if err != nil {
			t.Fatalf("FindRegisteredConsumers: %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("a registry under a previous id counted as a consumer: %v", got)
		}
	})

	t.Run("the current section's registry names the participant, whatever its system field says", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		rcWriteFile(t, dir, "space.yaml", renamedMirrorManifest)
		rcWriteConsumesYAML(t, dir, "beta", "XC-axon-widget", 1)
		rcWriteFile(t, dir, "gamma/consumes.yaml",
			"schema: consumes/v1\nsystem: gamma\ndependencies:\n  - contract: XC-axon-widget\n    major: 1\n    since: \"2026-01-01\"\n")
		got, err := FindRegisteredConsumers(dir, "XC-axon-widget", renamedManifestForTest(t))
		if err != nil {
			t.Fatalf("FindRegisteredConsumers: %v", err)
		}
		if len(got) != 1 || !got["gamma"] {
			t.Fatalf("got %v, want exactly {gamma: true}", got)
		}
	})

	t.Run("a mirror with no manifest reads every section as before", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		rcWriteConsumesYAML(t, dir, "beta", "XC-axon-widget", 1)
		got, err := FindRegisteredConsumers(dir, "XC-axon-widget", space.Manifest{})
		if err != nil || len(got) != 1 || !got["beta"] {
			t.Fatalf("got %v, %v; want {beta: true}", got, err)
		}
	})
}

// TestCanonicalizeAddressesMapsOldIDsAfterTheProjectionRead is the query layer's
// half of the rename: from, to and required approvers name the participant that
// holds the id now, the shared slices are not edited in place (the memo and the
// stored projection keep the ids the documents were written with), and a space
// that never renamed anything is left untouched.
func TestCanonicalizeAddressesMapsOldIDsAfterTheProjectionRead(t *testing.T) {
	t.Parallel()
	manifest, err := space.ParseManifest([]byte(renamedMirrorManifest))
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	to := []string{"beta", "axon"}
	approvers := []string{"beta"}
	artifacts := []foldedArtifact{{Env: envelopeProbe{ID: "XQ-beta-20260101-aaaa", From: "beta", To: to, RequiredApprovers: approvers}}}

	canonicalizeAddresses(artifacts, manifest)
	got := artifacts[0].Env
	gotTo := normalizeTo(got.To)
	if got.From != "gamma" || len(gotTo) != 2 || gotTo[0] != "gamma" || gotTo[1] != "axon" || len(got.RequiredApprovers) != 1 || got.RequiredApprovers[0] != "gamma" {
		t.Fatalf("canonicalised env = %+v", got)
	}
	if to[0] != "beta" || approvers[0] != "beta" {
		t.Fatalf("the shared slices were edited in place: to=%v approvers=%v", to, approvers)
	}

	plain := []foldedArtifact{{Env: envelopeProbe{From: "beta", To: []string{"beta"}}}}
	canonicalizeAddresses(plain, space.Manifest{Participants: []space.Participant{{System: "axon", Section: "axon", Status: fold.MembershipMember}}})
	if plain[0].Env.From != "beta" || normalizeTo(plain[0].Env.To)[0] != "beta" {
		t.Fatalf("a manifest without previous ids must change nothing: %+v", plain[0].Env)
	}
}

// TestCanonicalizeAddressesKeepsABroadcastAndTheListShape: `to: all` is a scalar
// string that envelopeProbe.isBroadcast asserts, so the rename must leave it
// exactly as written (turning it into []string{"all"} dropped every broadcast
// out of every inbox), and a list decoded from YAML ([]any) keeps that type.
func TestCanonicalizeAddressesKeepsABroadcastAndTheListShape(t *testing.T) {
	t.Parallel()
	manifest, err := space.ParseManifest([]byte(renamedMirrorManifest))
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	artifacts := []foldedArtifact{
		{Env: envelopeProbe{ID: "XA-axon-20260101-aaaa", From: "axon", To: "all"}},
		{Env: envelopeProbe{ID: "XQ-axon-20260101-bbbb", From: "axon", To: []any{"beta", "axon"}}},
	}

	canonicalizeAddresses(artifacts, manifest)

	broadcast := artifacts[0]
	if !broadcast.Env.isBroadcast() {
		t.Fatalf("a broadcast stopped being a broadcast after the rename: To = %#v", broadcast.Env.To)
	}
	if !addressedToMe(broadcast, "gamma") {
		t.Fatalf("the broadcast is not in the renamed system's inbox")
	}
	list, ok := artifacts[1].Env.To.([]any)
	if !ok || len(list) != 2 || list[0] != "gamma" || list[1] != "axon" {
		t.Fatalf("list `to` = %#v, want []any{gamma axon}", artifacts[1].Env.To)
	}
}

func renamedManifestForTest(t *testing.T) space.Manifest {
	t.Helper()
	manifest, err := space.ParseManifest([]byte(renamedMirrorManifest))
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	return manifest
}

// TestCanonicalizeAddressesMapsAHyphenatedOldID is the same read-side mapping
// for a system renamed away from a hyphenated id: a request addressed to
// `ideas-research` names `ideasresearch` after the projection read, so it is in
// that system's inbox. Before the previous-id grammar was widened the old id was
// dropped as "not a system id" and the address stayed what it was written as.
func TestCanonicalizeAddressesMapsAHyphenatedOldID(t *testing.T) {
	t.Parallel()
	manifest, err := space.ParseManifest([]byte(`schema: space/v1
space: getvisa
min_binary_version: 0.1.0
participants:
  - system: axon
    org: yura
    section: axon/
    owners: [ydnikolaev]
    status: active
    joined: 2026-07-28
  - system: ideasresearch
    org: ideas
    section: ideasresearch/
    owners: [misha-gh]
    status: active
    joined: 2026-07-28
    previous_ids: [ideas-research]
vendored: []
`))
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	to := []string{"ideas-research", "axon"}
	artifacts := []foldedArtifact{{Env: envelopeProbe{ID: "XW-axon-20261207-aaaa", From: "ideas-research", To: to}}}

	canonicalizeAddresses(artifacts, manifest)
	got := artifacts[0].Env
	gotTo := normalizeTo(got.To)
	if got.From != "ideasresearch" || len(gotTo) != 2 || gotTo[0] != "ideasresearch" || gotTo[1] != "axon" {
		t.Fatalf("canonicalised env = %+v, want from ideasresearch and to [ideasresearch axon]", got)
	}
	if to[0] != "ideas-research" {
		t.Fatalf("the shared slice was edited in place: %v", to)
	}
	if !addressedToMe(artifacts[0], "ideasresearch") {
		t.Fatal("the request addressed to the old hyphenated id is not in the renamed system's inbox")
	}
}
