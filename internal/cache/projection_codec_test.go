package cache

import (
	"encoding/binary"
	"math/rand"
	"reflect"
	"testing"
	"time"

	"github.com/ydnikolaev/a2ahub/internal/fold"
	"github.com/ydnikolaev/a2ahub/internal/provenance"
)

// roundTrip encodes and decodes one projection and fails the test on error.
func roundTrip(t *testing.T, fa []foldedArtifact, sk []SkippedFile) ([]foldedArtifact, []SkippedFile) {
	t.Helper()
	key := projectionKey{Head: "h", OwnSystem: "axon", Manifest: "m", Identity: "i", Tree: "t"}
	raw, err := encodeProjection(key, orderState{head: "h", count: 3, seq: map[string]int64{"a": 0, "b": 2}}, fa, sk)
	if err != nil {
		t.Fatalf("encodeProjection: %v", err)
	}
	st, rest, err := decodeProjectionHead(raw)
	if err != nil {
		t.Fatalf("decodeProjectionHead: %v", err)
	}
	if st.key != key || st.order.head != "h" || st.order.count != 3 || !reflect.DeepEqual(st.order.seq, map[string]int64{"a": 0, "b": 2}) {
		t.Fatalf("header round trip: %+v", st)
	}
	gotFA, gotSK, err := decodeProjectionBody(rest)
	if err != nil {
		t.Fatalf("decodeProjectionBody: %v", err)
	}
	return gotFA, gotSK
}

// TestProjectionCodec_RepresentationIsExact is what the codec exists for:
// nothing a reader can tell apart is lost. nil vs empty (readers test
// `== nil`), the three shapes of time.Parse's location, a bare-string and a
// list-valued `to`, the four unexported fields, and one map shared between
// artifacts staying one map.
func TestProjectionCodec_RepresentationIsExact(t *testing.T) {
	t.Parallel()
	shared := map[string]time.Time{"E1": time.Date(2026, 1, 2, 3, 4, 5, 6, time.UTC)}
	fixed := time.Date(2026, 3, 4, 5, 6, 7, 8, time.FixedZone("", 3*3600))
	named := time.Date(2026, 3, 4, 5, 6, 7, 0, time.FixedZone("EST", -5*3600))
	local := time.Unix(1_700_000_000, 5) // time.Unix is in time.Local, like a Parse that matched Local

	in := []foldedArtifact{
		{ // everything nil / zero
			SpaceID: "sp1",
		},
		{ // everything present but empty
			SpaceID: "sp1", RelPath: "a.md", Raw: []byte{}, Env: envelopeProbe{ID: "XA-1", To: []any{}},
			Result: fold.Result{
				Kind: fold.KindAnnouncement, State: fold.StatePublished,
				Responses: map[string]fold.State{}, Acks: map[string]bool{}, Approvals: map[string]bool{},
				Versions: map[string]fold.State{}, Flags: []fold.Flag{}, Applied: map[string]bool{},
			},
			Events:               []fold.Event{},
			EventEvidence:        map[string]provenance.EventEvidence{},
			ReceiptMismatches:    map[string]ReceiptMismatch{},
			EventRefs:            map[string][]refEntry{},
			EventAt:              map[string]time.Time{},
			EventNotes:           map[string]string{},
			EventReasonCodes:     map[string]string{},
			EventVerdicts:        map[string][]eventVerdictEntry{},
			OperationalItems:     []OperationalItem{},
			registryLateAdopters: []string{},
		},
		{ // populated, with the shared map and every time shape
			SpaceID: "sp1", RelPath: "b.md", Raw: []byte("body\x00\xff"), Digest: "sha256:x",
			Env:                           envelopeProbe{ID: "XA-2", Type: "announcement", To: "beta", Blocking: true, Refs: []refEntry{{Ref: "r", Note: "n"}}},
			Result:                        fold.Result{Kind: "announcement", State: "published", Acks: map[string]bool{"beta": true}, Flags: []fold.Flag{{Kind: fold.FlagIllegalTransition, EventULID: "E1", Subject: "XA-2"}}},
			Events:                        []fold.Event{{ULID: "E1", CommitSeq: 7, Subject: "XA-2", Transition: "publish", Actor: fold.Actor{Kind: "agent", Name: "n", System: "axon"}, Version: "1.0.0"}},
			EventAt:                       shared,
			LatestEventAt:                 fixed,
			LatestEventSeq:                7,
			LatestEventID:                 "E1",
			StateSince:                    named,
			Seq:                           -3,
			OrderKnown:                    true,
			EventVerdicts:                 map[string][]eventVerdictEntry{"E1": {{Index: 4, Verdict: "met", CauseOwner: "x"}}},
			EventEvidence:                 map[string]provenance.EventEvidence{"E1": {Receipt: "published", Actor: provenance.Actor{Name: "n", Session: "s"}}},
			DeprecatesMyDependency:        true,
			OperationalItems:              []OperationalItem{{Name: "n", State: "ready"}},
			registryLateAdopters:          []string{"beta", "gamma"},
			observedDeprecatedConsumption: true,
			moveOwed:                      true,
			expired:                       true,
		},
		{SpaceID: "sp1", RelPath: "c.md", EventAt: shared, LatestEventAt: local, Env: envelopeProbe{To: []any{"a", "b"}}},
		{SpaceID: "sp1", RelPath: "d.md", Env: envelopeProbe{To: map[string]any{"k": []any{1, true, 2.5, "s", nil, int64(9), uint64(10)}}}},
	}
	sk := []SkippedFile{{Path: "x.md", Reason: SkipReasonUnreadable}}

	got, gotSK := roundTrip(t, in, sk)
	if !reflect.DeepEqual(got, in) {
		for i := range in {
			if !reflect.DeepEqual(got[i], in[i]) {
				t.Errorf("artifact %d differs:\n got: %#v\nwant: %#v", i, got[i], in[i])
			}
		}
		t.FailNow()
	}
	if !reflect.DeepEqual(gotSK, sk) {
		t.Fatalf("skips %#v, want %#v", gotSK, sk)
	}
	if reflect.ValueOf(got[2].EventAt).Pointer() != reflect.ValueOf(got[3].EventAt).Pointer() {
		t.Error("a map shared between two artifacts decoded as two maps")
	}

	// nil stays nil, empty stays empty — DeepEqual says so, but say it by name.
	if got[0].Raw != nil || got[0].EventAt != nil || got[0].registryLateAdopters != nil {
		t.Error("a nil field decoded as non-nil")
	}
	if got[1].Raw == nil || got[1].EventAt == nil || got[1].registryLateAdopters == nil {
		t.Error("an empty field decoded as nil")
	}
	if got, _ := roundTrip(t, nil, nil); got != nil {
		t.Errorf("a nil index decoded as %#v", got)
	}
	if got, _ := roundTrip(t, []foldedArtifact{}, nil); got == nil || len(got) != 0 {
		t.Errorf("an empty index decoded as %#v", got)
	}
}

// TestProjectionCodec_RefusesWhatItCannotCarry: an unsupported dynamic value or
// a monotonic clock reading is an encode error — the projection is not
// written — never a silently altered value.
func TestProjectionCodec_RefusesWhatItCannotCarry(t *testing.T) {
	t.Parallel()
	key := projectionKey{Head: "h"}
	for name, fa := range map[string]foldedArtifact{
		"yaml timestamp in `to`":  {Env: envelopeProbe{To: time.Unix(1, 0)}},
		"map with non-string key": {Env: envelopeProbe{To: map[any]any{1: "x"}}},
		"monotonic time":          {LatestEventAt: time.Now()},
	} {
		if _, err := encodeProjection(key, orderState{head: "h", seq: map[string]int64{}}, []foldedArtifact{fa}, nil); err == nil {
			t.Errorf("%s: encoded without error", name)
		}
	}
}

// TestProjectionCodec_DamageNeverPanics feeds the decoder bodies with a valid
// checksum and damaged contents. Whatever it answers, it must not panic or
// allocate what the damaged counts claim.
func TestProjectionCodec_DamageNeverPanics(t *testing.T) {
	t.Parallel()
	in := []foldedArtifact{{
		SpaceID: "sp1", RelPath: "b.md", Raw: []byte("body"), Env: envelopeProbe{ID: "XA-2", To: []any{"a"}},
		EventAt: map[string]time.Time{"E": time.Date(2026, 1, 2, 3, 4, 5, 6, time.UTC)}, registryLateAdopters: []string{"x"},
		Result: fold.Result{Responses: map[string]fold.State{"r": "verified"}},
	}}
	key := projectionKey{Head: "h", OwnSystem: "axon", Manifest: "m", Identity: "i", Tree: "t"}
	raw, err := encodeProjection(key, orderState{head: "h", count: 1, seq: map[string]int64{"a": 0}}, in, []SkippedFile{{Path: "p", Reason: "r"}})
	if err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewSource(1))
	for i := 0; i < 3000; i++ {
		body := append([]byte(nil), raw[:len(raw)-4]...)
		for n := 1 + rng.Intn(3); n > 0; n-- {
			body[rng.Intn(len(body))] = byte(rng.Intn(256))
		}
		if i%5 == 0 {
			body = body[:rng.Intn(len(body))]
		}
		damaged := binary.LittleEndian.AppendUint32(body, projectionChecksum(body))
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("iteration %d: decoder panicked: %v", i, r)
				}
			}()
			if _, rest, err := decodeProjectionHead(damaged); err == nil {
				_, _, _ = decodeProjectionBody(rest)
			}
		}()
	}
}
