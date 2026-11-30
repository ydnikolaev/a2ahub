package cli

import (
	"strings"
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/space"
)

// TestDoctorSpaceIdentityNamesARenameAndItsFix: a configured id the manifest
// lists among its previous ids is a renamed space, and doctor says so and names
// `a2a sync` — not `a2a connect`, which is the answer for an id that was simply
// wrong. A previous_ids list that does not name the configured id changes
// nothing: that mismatch keeps its old message.
func TestDoctorSpaceIdentityNamesARenameAndItsFix(t *testing.T) {
	t.Parallel()
	cfg := space.ProjectConfig{Spaces: []space.Ref{{ID: "old-name", RepoURL: "https://example.invalid/o/a2a.git"}}}
	cases := []struct {
		name     string
		manifest string
		want     []string
		wantNot  []string
	}{
		{name: "renamed", manifest: "schema: space/v1\nspace: new-name\nmin_binary_version: 0.0.0\nparticipants: []\nprevious_ids:\n  - old-name\n",
			want:    []string{`configured id "old-name"`, `renamed to "new-name"`, "a2a sync"},
			wantNot: []string{"a2a connect"}},
		{name: "a previous id that is not the configured one", manifest: "schema: space/v1\nspace: new-name\nmin_binary_version: 0.0.0\nparticipants: []\nprevious_ids: [other]\n",
			want:    []string{`declares "new-name"`, "a2a connect"},
			wantNot: []string{"a2a sync"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cmd := newTestDoctorCommand()
			cmd.readFile = func(string) ([]byte, error) { return []byte(tc.manifest), nil }
			ok, detail := cmd.doctorCheckSpaceIdentity(cfg, space.MachineConfig{})
			if ok {
				t.Fatalf("want fail, got pass")
			}
			for _, want := range tc.want {
				if !strings.Contains(detail, want) {
					t.Fatalf("detail = %q, want it to contain %q", detail, want)
				}
			}
			for _, not := range tc.wantNot {
				if strings.Contains(detail, not) {
					t.Fatalf("detail = %q, must not contain %q", detail, not)
				}
			}
		})
	}
}
