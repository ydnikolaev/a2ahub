// size: small
package validate

import (
	"strings"
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/artifact"
)

// lagGraceDoc is a contract descriptor whose x_lag_grace_days line is the
// caller's, decoded through the two calls runCommonEnvelope makes before any
// policy runs (ParseFrontmatter, decodeEnvelope), so the value reaches the
// check as the production decoder types it (an int is an int64, not a float).
func lagGraceDoc(t *testing.T, typ, graceLine string) (string, any) {
	t.Helper()
	raw := "---\nschema: envelope/v2\nid: XC-axon-order\ntype: " + typ + "\ntitle: order\nspace: sp\nfrom: axon\nto: [seomatrix]\n" +
		"actor: {kind: agent, name: bot}\ncreated: 2026-12-01T09:00:00Z\ncategory: api\npriority: p3\nblocking: false\n" +
		"classification: internal\nversion: \"2.0.0\"\n" + graceLine + "---\nbody\n"
	fm, err := artifact.ParseFrontmatter([]byte(raw))
	if err != nil {
		t.Fatalf("ParseFrontmatter: %v", err)
	}
	env, instance, err := decodeEnvelope(fm.YAML)
	if err != nil {
		t.Fatalf("decodeEnvelope: %v", err)
	}
	return env.Type, instance
}

// TestLagGracePolicy is POL-030: the grace a provider declares is a whole
// number of days from 0 to 3650; anything else on a contract is refused, an
// absent key is silent, and the key means nothing on any other type.
func TestLagGracePolicy(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		typ       string
		graceLine string
		refused   bool
	}{
		{"negative", "contract", "x_lag_grace_days: -1\n", true},
		{"past the ceiling", "contract", "x_lag_grace_days: 3651\n", true},
		{"a string", "contract", "x_lag_grace_days: thirty\n", true},
		{"a number as a string", "contract", "x_lag_grace_days: \"30\"\n", true},
		{"a fraction", "contract", "x_lag_grace_days: 1.5\n", true},
		{"a boolean", "contract", "x_lag_grace_days: true\n", true},
		{"present but null", "contract", "x_lag_grace_days:\n", true},
		{"zero is a grace of none", "contract", "x_lag_grace_days: 0\n", false},
		{"thirty", "contract", "x_lag_grace_days: 30\n", false},
		{"the ceiling itself", "contract", "x_lag_grace_days: 3650\n", false},
		{"an absent key", "contract", "", false},
		{"another type is not judged", "decision", "x_lag_grace_days: -1\n", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			typ, instance := lagGraceDoc(t, tc.typ, tc.graceLine)
			violations := checkLagGrace(typ, instance)
			if !tc.refused {
				if len(violations) != 0 {
					t.Fatalf("violations = %+v, want none", violations)
				}
				return
			}
			if len(violations) != 1 {
				t.Fatalf("violations = %+v, want exactly one", violations)
			}
			v := violations[0]
			if v.Code != "POL-030" || v.Class != ClassPolicy || v.Severity != SeverityReject || v.Path != "x_lag_grace_days" {
				t.Fatalf("violation = %+v, want POL-030 / policy / reject on x_lag_grace_days", v)
			}
			if !strings.Contains(v.Message, "0 to 3650") {
				t.Fatalf("message %q does not state the grammar", v.Message)
			}
		})
	}
}
