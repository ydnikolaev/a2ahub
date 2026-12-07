package cache

import (
	"context"
	"reflect"
	"testing"
	"time"
)

func unreachableStore(t *testing.T, fx *fixtureSpace) *Store {
	t.Helper()
	return NewStore("axon", t.TempDir(), []SpaceMirror{{SpaceID: "sp1", Dir: fx.dir, Manifest: mustManifest(t, fx)}},
		func() time.Time { return time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC) }, 0)
}

// submitRequest commits one open work request from axon to the given addressees.
func submitRequest(fx *fixtureSpace, id string, to []string, seed int) {
	base := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	fx.commitArtifact("axon/exchanges/"+id+".md", wr(id, id, "axon", to, "p2", false), "body")
	fx.commitEvent("axon", fxULID(seed), evt(id, "submit", "axon", base))
}

// TestUnreachableAddressees: an open request whose addressee the manifest does
// not resolve is reported with the address and why; one addressed to a current
// id, to a previous id a participant owns (hyphenated included), or to `all` is
// not.
func TestUnreachableAddressees(t *testing.T) {
	t.Parallel()
	fx := newFixtureSpace(t,
		fixtureParticipant{System: "axon"},
		fixtureParticipant{System: "ideasresearch", PreviousIDs: []string{"ideas-research"}},
		fixtureParticipant{System: "gone", Status: "left"},
	)
	submitRequest(fx, "XW-axon-20261201-ok01", []string{"ideasresearch"}, 1)
	submitRequest(fx, "XW-axon-20261201-ok02", []string{"ideas-research"}, 2) // a previous id the participant owns
	submitRequest(fx, "XW-axon-20261201-bad1", []string{"nobody", "ideasresearch"}, 3)
	submitRequest(fx, "XW-axon-20261201-bad2", []string{"gone"}, 4)
	submitRequest(fx, "XW-axon-20261201-bad3", []string{"my-project"}, 5) // an old id nobody owns

	got, err := unreachableStore(t, fx).UnreachableAddressees(context.Background())
	if err != nil {
		t.Fatalf("UnreachableAddressees: %v", err)
	}
	want := []UnreachableAddressee{
		{SpaceID: "sp1", ArtifactID: "XW-axon-20261201-bad1", Address: "nobody", Reason: UnreachableUnknownID},
		{SpaceID: "sp1", ArtifactID: "XW-axon-20261201-bad2", Address: "gone", Reason: UnreachableParticipantLeft},
		{SpaceID: "sp1", ArtifactID: "XW-axon-20261201-bad3", Address: "my-project", Reason: UnreachableUnknownID},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("UnreachableAddressees =\n%+v\nwant\n%+v", got, want)
	}
}

// TestUnreachableAddresseesIgnoresTerminalAndBroadcast: a request that reached a
// terminal state has nobody left to wait for it, and `to: all` addresses every
// participant, so neither is a request that is lost.
func TestUnreachableAddresseesIgnoresTerminalAndBroadcast(t *testing.T) {
	t.Parallel()
	fx := newFixtureSpace(t, fixtureParticipant{System: "axon"})
	base := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

	const closed = "XW-axon-20261201-clo1"
	fx.commitArtifact("axon/exchanges/"+closed+".md", wr(closed, closed, "axon", []string{"nobody"}, "p2", false), "body")
	fx.commitEvent("axon", fxULID(1), evt(closed, "submit", "axon", base))
	fx.commitEvent("axon", fxULID(2), evt(closed, "cancel", "axon", base.Add(time.Hour)))

	const broadcast = "XW-axon-20261201-all1"
	fields := wr(broadcast, broadcast, "axon", nil, "p2", false)
	fields["to"] = "all"
	fx.commitArtifact("axon/exchanges/"+broadcast+".md", fields, "body")
	fx.commitEvent("axon", fxULID(3), evt(broadcast, "submit", "axon", base))

	got, err := unreachableStore(t, fx).UnreachableAddressees(context.Background())
	if err != nil {
		t.Fatalf("UnreachableAddressees: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("UnreachableAddressees = %+v, want none: the closed request and the broadcast reach nobody wrongly", got)
	}
}

// TestUnreachableAddresseesIgnoresCourtesyAddresses: an announcement's `to:` is
// a courtesy snapshot, so an unknown id there is not a lost request.
func TestUnreachableAddresseesIgnoresCourtesyAddresses(t *testing.T) {
	t.Parallel()
	fx := newFixtureSpace(t, fixtureParticipant{System: "axon"})
	base := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	const id = "XA-axon-20261201-ann1"
	fx.commitArtifact("axon/announcements/"+id+".md", map[string]any{
		"schema": "envelope/v1", "id": id, "type": "announcement", "title": "status update",
		"space": "fixture-space", "from": "axon", "to": []string{"nobody"},
		"actor":   map[string]any{"kind": "agent", "name": "axon-bot"},
		"created": fxAt(base), "priority": "p2", "blocking": false, "classification": "internal",
	}, "informational only")
	fx.commitEvent("axon", fxULID(1), map[string]any{
		"subject": id, "transition": "publish",
		"actor": map[string]any{"kind": "agent", "name": "axon-bot", "system": "axon"},
		"at":    fxAt(base.Add(time.Minute)),
	})

	got, err := unreachableStore(t, fx).UnreachableAddressees(context.Background())
	if err != nil {
		t.Fatalf("UnreachableAddressees: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("UnreachableAddressees = %+v, want none: an announcement's to: is a courtesy snapshot", got)
	}
}
