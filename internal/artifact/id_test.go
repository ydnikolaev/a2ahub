package artifact

import (
	"errors"
	"testing"
	"time"
)

func TestMintStandingID(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name           string
		prefix, system string
		slug           string
		want           string
		wantErr        error
	}{
		{name: "simple", prefix: "XC", system: "axon", slug: "ingest", want: "XC-axon-ingest"},
		{name: "slug with hyphens", prefix: "XR", system: "axon", slug: "country-vocabulary", want: "XR-axon-country-vocabulary"},
		{name: "empty slug rejected", prefix: "XC", system: "axon", slug: "", wantErr: ErrEmptyField},
		{name: "empty system rejected", prefix: "XC", system: "", slug: "ingest", wantErr: ErrEmptyField},
		{name: "empty prefix rejected", prefix: "", system: "axon", slug: "ingest", wantErr: ErrEmptyField},
		{name: "hyphenated system rejected", prefix: "XC", system: "my-system", slug: "ingest", wantErr: ErrMalformedID},
		{name: "lowercase prefix rejected", prefix: "xc", system: "axon", slug: "ingest", wantErr: ErrMalformedID},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := MintStandingID(tc.prefix, tc.system, tc.slug)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("MintStandingID(%q,%q,%q) error = %v, want errors.Is %v", tc.prefix, tc.system, tc.slug, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("MintStandingID(%q,%q,%q) unexpected error: %v", tc.prefix, tc.system, tc.slug, err)
			}
			if got != tc.want {
				t.Fatalf("MintStandingID(%q,%q,%q) = %q, want %q", tc.prefix, tc.system, tc.slug, got, tc.want)
			}

			// Round-trip through ParseID.
			parsed, err := ParseID(got)
			if err != nil {
				t.Fatalf("ParseID(%q) unexpected error: %v", got, err)
			}
			if parsed.Class != ClassStanding || parsed.Prefix != tc.prefix || parsed.System != tc.system || parsed.Slug != tc.slug {
				t.Fatalf("ParseID(%q) = %+v, want prefix=%q system=%q slug=%q class=standing", got, parsed, tc.prefix, tc.system, tc.slug)
			}
		})
	}
}

func TestMintExchangeIDAt(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 7, 21, 15, 4, 5, 0, time.UTC)
	entropy := deterministicEntropy{seed: []byte{0, 0, 0, 0}} // -> "0000" in the alphabet

	got, err := MintExchangeIDAt("XQ", "axon", at, entropy)
	if err != nil {
		t.Fatalf("MintExchangeIDAt unexpected error: %v", err)
	}
	want := "XQ-axon-20260721-0000"
	if got != want {
		t.Fatalf("MintExchangeIDAt = %q, want %q", got, want)
	}

	parsed, err := ParseID(got)
	if err != nil {
		t.Fatalf("ParseID(%q) unexpected error: %v", got, err)
	}
	if parsed.Class != ClassExchangeBroadcast || parsed.Prefix != "XQ" || parsed.System != "axon" || parsed.Date != "20260721" || parsed.Rand != "0000" {
		t.Fatalf("ParseID(%q) = %+v, want exchange-broadcast XQ/axon/20260721/0000", got, parsed)
	}
}

func TestMintExchangeIDAt_rejectsBadInputs(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 7, 21, 0, 0, 0, 0, time.UTC)
	entropy := deterministicEntropy{seed: []byte{1, 2, 3, 4}}

	cases := []struct {
		name           string
		prefix, system string
		wantErr        error
	}{
		{name: "empty prefix", prefix: "", system: "axon", wantErr: ErrEmptyField},
		{name: "empty system", prefix: "XQ", system: "", wantErr: ErrEmptyField},
		{name: "hyphenated system", prefix: "XQ", system: "my-system", wantErr: ErrMalformedID},
		{name: "lowercase prefix", prefix: "xq", system: "axon", wantErr: ErrMalformedID},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := MintExchangeIDAt(tc.prefix, tc.system, at, entropy)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("MintExchangeIDAt(%q,%q) error = %v, want errors.Is %v", tc.prefix, tc.system, err, tc.wantErr)
			}
		})
	}
}

// TestMintExchangeID_smokeEntropySourceIsLive smoke-tests the real crypto/rand
// path: it catches a STUCK or degenerate entropy source, which is the only
// failure mode this test can honestly detect.
//
// It used to demand ZERO collisions across 200 mints, and that assertion was
// mathematically false. The §3.3 suffix is 4 characters of Crockford base32, so
// the space is 32^4 = 1,048,576 values, and the birthday probability over 200
// draws is 1 - exp(-200*199/(2*1048576)) ≈ **1.9% per run**. That is roughly one
// red `make ceiling-check` in every 53 — for no defect at all. Confirmed empirically
// (`-count=400` reproduces it several times), and it is exactly the class P40
// exists to treat: a gate that fails at random teaches people to re-run it
// instead of read it, and then a real failure gets re-run too.
//
// What IS guaranteed: a working generator yields ~199 distinct values out of 200
// (expected collisions ≈ 0.019), while a broken one — a stuck reader, a
// zero-filled buffer, a mis-sliced alphabet — yields 1, or a handful. The floor
// below sits far under the honest expectation and far above any degenerate
// source, so it cannot red by chance and cannot stay green on a dead generator.
//
// The remaining question is a PRODUCT question, not this test's: 4 base32
// characters give one system one day about 1,200 artifacts before a coin-flip
// collision. Fine for humans and small fleets, worth revisiting for a large
// automated one — and it is protocol-visible (plan §3.3 mandates the rand4
// shape), so it is a decision, not a fix. Filed rather than silently widened.
func TestMintExchangeID_smokeEntropySourceIsLive(t *testing.T) {
	t.Parallel()

	const mints = 200
	// 190 of 200 distinct tolerates ten collisions where 0.019 are expected —
	// a ~10-sigma margin against chance — while a stuck source produces 1.
	const minDistinct = 190

	seen := make(map[string]bool, mints)
	for i := 0; i < mints; i++ {
		id, err := MintExchangeID("XQ", "axon")
		if err != nil {
			t.Fatalf("MintExchangeID unexpected error on iteration %d: %v", i, err)
		}
		seen[id] = true
	}
	if len(seen) < minDistinct {
		t.Fatalf("MintExchangeID produced only %d distinct ids out of %d mints (want >= %d): "+
			"the entropy source looks stuck or degenerate, not merely unlucky — %d distinct would need "+
			"a birthday coincidence far beyond chance for a 32^4 space",
			len(seen), mints, minDistinct, len(seen))
	}
}

// TestMintExchangeID_smokeFloorCatchesAStuckSource is the teeth for the floor
// above. A distinctness floor is only worth having if a degenerate entropy
// source actually trips it — otherwise it is a number that always passes, which
// is what the zero-collision assertion had effectively become in the other
// direction (a number that sometimes failed for no reason).
//
// A reader that always yields the same bytes is the realistic shape of the bug:
// a mis-wired DI seam handing over a fixed buffer, or an entropy device that
// stopped. It produces exactly ONE distinct id, far below the floor.
func TestMintExchangeID_smokeFloorCatchesAStuckSource(t *testing.T) {
	t.Parallel()

	stuck := stuckReader{}
	at := time.Date(2026, 7, 25, 0, 0, 0, 0, time.UTC)

	seen := make(map[string]bool, 200)
	for i := 0; i < 200; i++ {
		id, err := MintExchangeIDAt("XQ", "axon", at, stuck)
		if err != nil {
			t.Fatalf("MintExchangeIDAt(stuck) unexpected error: %v", err)
		}
		seen[id] = true
	}
	if len(seen) != 1 {
		t.Fatalf("a stuck entropy source produced %d distinct ids, want exactly 1 — "+
			"this test can no longer prove the distinctness floor above has teeth", len(seen))
	}
	if len(seen) >= 190 {
		t.Fatal("unreachable given the check above, kept as an explicit statement: " +
			"a stuck source must fall BELOW the floor the live-source test enforces")
	}
}

// stuckReader is an entropy source that never changes — the degenerate case.
type stuckReader struct{}

func (stuckReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 0x7f
	}
	return len(p), nil
}

func TestParseID_malformed(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   string
	}{
		{name: "empty string", in: ""},
		{name: "missing system", in: "XC-slug"},
		{name: "malformed prefix (lowercase)", in: "xc-axon-ingest"},
		{name: "malformed prefix (digits)", in: "X1-axon-ingest"},
		{name: "empty slug/rest", in: "XC-axon-"},
		{name: "wrong date length", in: "XQ-axon-2026072-k3f9"},
		{name: "non-base32 suffix (uppercase)", in: "XQ-axon-20260721-K3F9"},
		{name: "non-base32 suffix (invalid char i)", in: "XQ-axon-20260721-i3f9"},
		{name: "non-base32 suffix (too short)", in: "XQ-axon-20260721-k3f"},
		// Security: a standing slug must not carry a path traversal — the
		// slug flows into layout.ProvidesContract/Exchange (path.Join), so an
		// escaping slug would be a local file-read oracle (D-014).
		{name: "slug path traversal (dotdot)", in: "XC-axon-../../../../etc/passwd"},
		{name: "slug with slash", in: "XC-axon-provides/secret"},
		{name: "slug with dot segment", in: "XC-axon-a.b"},
		{name: "slug uppercase", in: "XC-axon-Ingest"},
		{name: "slug leading hyphen", in: "XC-axon--ingest"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := ParseID(tc.in)
			if !errors.Is(err, ErrMalformedID) {
				t.Fatalf("ParseID(%q) error = %v, want errors.Is ErrMalformedID", tc.in, err)
			}
		})
	}
}

func TestParseID_valid(t *testing.T) {
	t.Parallel()

	standing, err := ParseID("XC-axon-ingest")
	if err != nil {
		t.Fatalf("ParseID(standing) unexpected error: %v", err)
	}
	if standing.Class != ClassStanding || standing.Prefix != "XC" || standing.System != "axon" || standing.Slug != "ingest" {
		t.Fatalf("ParseID(standing) = %+v, unexpected", standing)
	}

	exchange, err := ParseID("XQ-axon-20260721-k3f9")
	if err != nil {
		t.Fatalf("ParseID(exchange) unexpected error: %v", err)
	}
	if exchange.Class != ClassExchangeBroadcast || exchange.Prefix != "XQ" || exchange.System != "axon" || exchange.Date != "20260721" || exchange.Rand != "k3f9" {
		t.Fatalf("ParseID(exchange) = %+v, unexpected", exchange)
	}
}

func TestValidate(t *testing.T) {
	t.Parallel()

	id, err := ParseID("XC-axon-ingest")
	if err != nil {
		t.Fatalf("ParseID unexpected error: %v", err)
	}

	t.Run("both guards pass", func(t *testing.T) {
		t.Parallel()
		if err := Validate(id, "axon/provides/ingest/XC-axon-ingest.md"); err != nil {
			t.Fatalf("Validate() unexpected error: %v", err)
		}
	})

	t.Run("filename stem mismatch only", func(t *testing.T) {
		t.Parallel()
		err := Validate(id, "axon/provides/ingest/XC-axon-wrong.md")
		if !errors.Is(err, ErrIDMismatch) {
			t.Fatalf("Validate() error = %v, want errors.Is ErrIDMismatch", err)
		}
		if errors.Is(err, ErrSectionMismatch) {
			t.Fatalf("Validate() unexpectedly also reports ErrSectionMismatch: %v", err)
		}
	})

	t.Run("owning section mismatch only", func(t *testing.T) {
		t.Parallel()
		err := Validate(id, "seomatrix/provides/ingest/XC-axon-ingest.md")
		if !errors.Is(err, ErrSectionMismatch) {
			t.Fatalf("Validate() error = %v, want errors.Is ErrSectionMismatch", err)
		}
		if errors.Is(err, ErrIDMismatch) {
			t.Fatalf("Validate() unexpectedly also reports ErrIDMismatch: %v", err)
		}
	})

	t.Run("both guards fail", func(t *testing.T) {
		t.Parallel()
		err := Validate(id, "seomatrix/provides/ingest/XC-axon-wrong.md")
		if !errors.Is(err, ErrIDMismatch) {
			t.Fatalf("Validate() error = %v, want errors.Is ErrIDMismatch", err)
		}
		if !errors.Is(err, ErrSectionMismatch) {
			t.Fatalf("Validate() error = %v, want errors.Is ErrSectionMismatch", err)
		}
	})
}

func TestValidateAtProvidesContract(t *testing.T) {
	t.Parallel()

	id, err := ParseID("XC-axon-ingest")
	if err != nil {
		t.Fatalf("ParseID unexpected error: %v", err)
	}

	t.Run("the fixed contract.md filename passes", func(t *testing.T) {
		t.Parallel()
		// The whole point: the stem is the literal "contract", never the
		// id — under the default placement this path is unconditionally
		// ErrIDMismatch (which made every contract unpublishable).
		if err := ValidateAt(id, "axon/provides/ingest/contract.md", PlacementProvidesContract); err != nil {
			t.Fatalf("ValidateAt() unexpected error: %v", err)
		}
		if err := Validate(id, "axon/provides/ingest/contract.md"); !errors.Is(err, ErrIDMismatch) {
			t.Fatalf("default placement should still red the fixed filename, got %v", err)
		}
	})

	t.Run("wrong slug directory is still an id mismatch", func(t *testing.T) {
		t.Parallel()
		err := ValidateAt(id, "axon/provides/other-feed/contract.md", PlacementProvidesContract)
		if !errors.Is(err, ErrIDMismatch) {
			t.Fatalf("ValidateAt() error = %v, want errors.Is ErrIDMismatch", err)
		}
	})

	t.Run("wrong filename under the right slug is an id mismatch", func(t *testing.T) {
		t.Parallel()
		err := ValidateAt(id, "axon/provides/ingest/descriptor.md", PlacementProvidesContract)
		if !errors.Is(err, ErrIDMismatch) {
			t.Fatalf("ValidateAt() error = %v, want errors.Is ErrIDMismatch", err)
		}
	})

	t.Run("foreign section reports both guards", func(t *testing.T) {
		t.Parallel()
		err := ValidateAt(id, "seomatrix/provides/ingest/contract.md", PlacementProvidesContract)
		if !errors.Is(err, ErrSectionMismatch) {
			t.Fatalf("ValidateAt() error = %v, want errors.Is ErrSectionMismatch", err)
		}
		if !errors.Is(err, ErrIDMismatch) {
			t.Fatalf("a path outside the id's own section cannot identify it; got %v", err)
		}
	})

	t.Run("an exchange-class id can never satisfy this placement", func(t *testing.T) {
		t.Parallel()
		exchangeID, perr := ParseID("XQ-axon-20260721-k3f9")
		if perr != nil {
			t.Fatalf("ParseID unexpected error: %v", perr)
		}
		err := ValidateAt(exchangeID, "axon/provides/k3f9/contract.md", PlacementProvidesContract)
		if !errors.Is(err, ErrIDMismatch) {
			t.Fatalf("ValidateAt() error = %v, want errors.Is ErrIDMismatch", err)
		}
	})
}

func TestValidateAtSpaceLevel(t *testing.T) {
	t.Parallel()

	id, err := ParseID("XD-axon-20260802-r1w9")
	if err != nil {
		t.Fatalf("ParseID unexpected error: %v", err)
	}

	t.Run("decisions/<id>.md passes", func(t *testing.T) {
		t.Parallel()
		if err := ValidateAt(id, "decisions/XD-axon-20260802-r1w9.md", PlacementSpaceLevel); err != nil {
			t.Fatalf("ValidateAt() unexpected error: %v", err)
		}
		if err := Validate(id, "decisions/XD-axon-20260802-r1w9.md"); !errors.Is(err, ErrSectionMismatch) {
			t.Fatalf("default placement should still red the space-level dir, got %v", err)
		}
	})

	t.Run("the stem guard still applies", func(t *testing.T) {
		t.Parallel()
		err := ValidateAt(id, "decisions/XD-axon-20260802-wrong.md", PlacementSpaceLevel)
		if !errors.Is(err, ErrIDMismatch) {
			t.Fatalf("ValidateAt() error = %v, want errors.Is ErrIDMismatch", err)
		}
		if errors.Is(err, ErrSectionMismatch) {
			t.Fatalf("space-level placement must never report a section mismatch: %v", err)
		}
	})
}

// deterministicEntropy is a fixed io.Reader for testable mint calls —
// every Read fills from seed cyclically.
type deterministicEntropy struct{ seed []byte }

func (d deterministicEntropy) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = d.seed[i%len(d.seed)]
	}
	return len(p), nil
}

// MintStandingID must never produce an id its own ParseID and the envelope
// schema would reject. The slug was previously unchecked, and the gap was
// reachable straight from the CLI: `a2a contract new <slug>` takes the slug
// positionally, so `a2a contract new --slug my-thing` minted
// `XC-bravo---slug` from the literal flag name and silently discarded
// `my-thing`. `a2a validate` then refused the draft with SCH-007 on the one
// field the tool itself had generated (observed on P36's live matrix,
// 2026-07-24).
func TestMintStandingIDRejectsAMalformedSlug(t *testing.T) {
	t.Parallel()

	for name, slug := range map[string]string{
		"a flag name":       "--slug",
		"a leading hyphen":  "-thing",
		"a trailing hyphen": "thing-",
		"a double hyphen":   "my--thing",
		"uppercase":         "MyThing",
		"an underscore":     "my_thing",
		"a space":           "my thing",
		"a path separator":  "my/thing",
		"a dot":             "my.thing",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := MintStandingID("XC", "bravo", slug)
			if err == nil {
				t.Fatalf("MintStandingID minted %q from slug %q — ParseID and the envelope schema both reject it", got, slug)
			}
			if !errors.Is(err, ErrMalformedID) {
				t.Errorf("err = %v, want ErrMalformedID", err)
			}
		})
	}
}

// The shapes a standing slug is meant to allow must keep working — the guard
// above must not be so strict that it refuses legitimate slugs.
func TestMintStandingIDAcceptsLegitimateSlugs(t *testing.T) {
	t.Parallel()

	for _, slug := range []string{"ingest", "todo-feed", "matrix-contract-v2", "v2", "a1b2c3"} {
		want := "XC-bravo-" + slug
		got, err := MintStandingID("XC", "bravo", slug)
		if err != nil {
			t.Fatalf("MintStandingID(%q): %v", slug, err)
		}
		if got != want {
			t.Errorf("MintStandingID(%q) = %q, want %q", slug, got, want)
		}
		// Round-trip: what Mint produces, Parse must accept.
		if _, err := ParseID(got); err != nil {
			t.Errorf("ParseID(%q): %v", got, err)
		}
	}
}

// TestIsValidSystem pins the one grammar a NEW system id must meet to mint
// artifact ids (fb-20261110-732823): the same shape MintStandingID enforces,
// so the check and the minting cannot drift.
func TestIsValidSystem(t *testing.T) {
	t.Parallel()
	cases := []struct {
		system string
		want   bool
	}{
		{"axon", true},
		{"myproject", true},
		{"billing2", true},
		{"7up", true},
		{"", false},
		{"my-project", false},
		{"-", false},
		{"Axon", false},
		{"under_score", false},
		{"two words", false},
		{"dot.ted", false},
	}
	for _, tc := range cases {
		t.Run(tc.system, func(t *testing.T) {
			t.Parallel()
			if got := IsValidSystem(tc.system); got != tc.want {
				t.Errorf("IsValidSystem(%q) = %v, want %v", tc.system, got, tc.want)
			}
			// The check and the minter must agree on every input.
			_, err := MintStandingID("DR", tc.system, "slug")
			if (err == nil) != tc.want {
				t.Errorf("MintStandingID(system=%q) err = %v, disagrees with IsValidSystem = %v", tc.system, err, tc.want)
			}
		})
	}
}

// TestIsValidPreviousID pins the grammar of an id recorded as a previous id: the
// hyphenated shape IsValidSystem refuses, because a rename is the way a system
// leaves such an id behind.
func TestIsValidPreviousID(t *testing.T) {
	t.Parallel()
	cases := []struct {
		id   string
		want bool
	}{
		{"axon", true},
		{"ideas-research", true},
		{"a-b-c", true},
		{"7up", true},
		{"my-project2", true},
		{"", false},
		{"-", false},
		{"-lead", false},
		{"trail-", false},
		{"double--hyphen", false},
		{"Axon", false},
		{"under_score", false},
		{"two words", false},
		{"dot.ted", false},
		{"a/b", false},
	}
	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			t.Parallel()
			if got := IsValidPreviousID(tc.id); got != tc.want {
				t.Errorf("IsValidPreviousID(%q) = %v, want %v", tc.id, got, tc.want)
			}
		})
	}
	// Wider than IsValidSystem, never narrower: every id a system may be minted
	// with is a valid previous id.
	for _, id := range []string{"axon", "myproject", "billing2", "7up"} {
		if IsValidSystem(id) && !IsValidPreviousID(id) {
			t.Errorf("%q is a valid system but not a valid previous id", id)
		}
	}
}
