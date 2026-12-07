package avatar

import (
	"reflect"
	"testing"
)

func TestMonogramsDeriveFromTheSystemID(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		systems []string
		want    map[string]string
	}{
		{"first two characters", []string{"atlas"}, map[string]string{"atlas": "AT"}},
		{"two words read as their initials", []string{"devkit-core"}, map[string]string{"devkit-core": "DC"}},
		{"single character", []string{"x"}, map[string]string{"x": "X"}},
		{"no letter or digit", []string{"--"}, map[string]string{"--": "?"}},
		{
			// The owner string of every local system is `local:<system>`; the
			// monogram must not see it, so these two never both read "LO".
			"two systems sharing a prefix differ",
			[]string{"sky", "sketchdom"},
			map[string]string{"sketchdom": "SK", "sky": "SY"},
		},
		{"duplicate input is one entry", []string{"atlas", "atlas"}, map[string]string{"atlas": "AT"}},
		{"empty set", nil, map[string]string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := Monograms(tc.systems); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Monograms(%q) = %v, want %v", tc.systems, got, tc.want)
			}
		})
	}
}

func TestMonogramsDoNotDependOnInputOrder(t *testing.T) {
	t.Parallel()

	forward := Monograms([]string{"sky", "sketchdom", "seomatrix"})
	reverse := Monograms([]string{"seomatrix", "sketchdom", "sky"})
	if !reflect.DeepEqual(forward, reverse) {
		t.Errorf("input order changed the result: %v vs %v", forward, reverse)
	}
	seen := map[string]string{}
	for system, code := range forward {
		if other, dup := seen[code]; dup {
			t.Errorf("systems %q and %q share monogram %q", other, system, code)
		}
		seen[code] = system
	}
}

func TestMonogramsKeepPreferredCodeWhenNoFreePairExists(t *testing.T) {
	t.Parallel()

	// "ab" and "a-b" both prefer AB and only contain the letters A and B.
	got := Monograms([]string{"a-b", "ab"})
	if got["a-b"] != "AB" || got["ab"] != "AB" {
		t.Errorf("Monograms = %v, want both ids to keep AB (no letters left to invent a distinct pair)", got)
	}
}
