// size: small
package contractlag

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

var judgeNow = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

func pairing(side string, above time.Time, grace any) Pairing {
	return Pairing{
		Side: side, Space: "sp1", Contract: "XC-axon-ingest", Consumer: "seomatrix", Provider: "axon",
		PinnedMajor: 1, LatestVersion: "2.0.0", LatestMajor: 2, AboveSince: above, Grace: grace,
	}
}

func judgeOne(p Pairing) Row {
	report := Judge(Input{Pairings: []Pairing{p}, Complete: true}, judgeNow)
	return report.Rows[0]
}

// checkStates holds every grace state on one pairing: the boundary
// instant is past, one second before it is within, and a declaration that
// cannot be judged is unjudged rather than none (anti-pattern 22).
func checkStates(t *testing.T) {
	const days = 30
	published := judgeNow.Add(-days * 24 * time.Hour)
	tests := []struct {
		name string
		in   Pairing
		want string
	}{
		{"no grace declared", pairing(SideConsumer, published, nil), GraceNone},
		{"one second before the end", pairing(SideConsumer, published.Add(time.Second), days), GraceWithin},
		{"exactly at the end", pairing(SideConsumer, published, days), GracePast},
		{"long past", pairing(SideProvider, published.Add(-24*time.Hour), days), GracePast},
		{"zero days is past at once", pairing(SideConsumer, judgeNow, 0), GracePast},
		{"unknown publish date", pairing(SideConsumer, time.Time{}, days), GraceUnjudged},
		{"a value that does not parse", pairing(SideConsumer, published, "30"), GraceUnjudged},
		{"a null declaration", pairing(SideConsumer, published, nullGrace{}), GraceUnjudged},
		{"majors that could not be compared", func() Pairing {
			p := pairing(SideConsumer, published, nil)
			p.Fault = "provider version \"x\" is not a version"
			return p
		}(), GraceUnjudged},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			row := judgeOne(tc.in)
			if row.GraceState != tc.want {
				t.Fatalf("grace_state = %q, want %q (row %+v)", row.GraceState, tc.want, row)
			}
			if tc.want == GraceUnjudged && row.Reason == "" {
				t.Fatalf("an unjudged row must say why: %+v", row)
			}
		})
	}
}

// checkBothSidesFromOneInput holds REQ-2: a consumer and a provider
// pairing come out of one input, grouped consumer first, and a deprecated-v1 pin
// with v2 out is a row like any other (LR-5).
func checkBothSidesFromOneInput(t *testing.T) {
	provider := pairing(SideProvider, judgeNow.Add(-time.Hour), nil)
	consumer := pairing(SideConsumer, judgeNow.Add(-time.Hour), nil)
	consumer.Contract = "XC-axon-legacy"
	report := Judge(Input{Pairings: []Pairing{provider, consumer}, Complete: true}, judgeNow)
	if len(report.Rows) != 2 || report.Rows[0].Side != SideConsumer || report.Rows[1].Side != SideProvider {
		t.Fatalf("rows = %+v, want consumer then provider", report.Rows)
	}
	if report.Rows[0].Contract != "XC-axon-legacy" {
		t.Fatalf("the deprecated-v1 pin lost its row: %+v", report.Rows[0])
	}
	text := strings.Join(report.Lines(), "\n")
	for _, want := range []string{"as consumer:", "as provider:", "local-mirror", "XC-axon-legacy"} {
		if !strings.Contains(text, want) {
			t.Errorf("Lines() lacks %q:\n%s", want, text)
		}
	}
}

// checkVerdictPrecedence holds past > unmeasured > clean: a measured
// failure is definite, so it wins over an incomplete read.
func checkVerdictPrecedence(t *testing.T) {
	past := pairing(SideConsumer, judgeNow.Add(-48*time.Hour), 1)
	unjudged := pairing(SideConsumer, time.Time{}, 7)
	within := pairing(SideConsumer, judgeNow.Add(-time.Hour), 7)
	degraded := []Degradation{{Space: "sp1", System: "axon", Path: "axon/consumes.yaml", Code: "unreadable-registry", Reason: "boom"}}
	tests := []struct {
		name     string
		in       Input
		want     string
		wantPast string
	}{
		{"past with an incomplete read", Input{Pairings: []Pairing{past}, Complete: false, Degradations: degraded}, VerdictObjections, "1 pairing(s) past grace"},
		{"past with an unjudged row", Input{Pairings: []Pairing{past, unjudged}, Complete: true}, VerdictObjections, "1 pairing(s) past grace"},
		{"unjudged row", Input{Pairings: []Pairing{within, unjudged}, Complete: true}, VerdictUnmeasured, ""},
		{"incomplete read, nothing past", Input{Pairings: []Pairing{within}, Complete: false, Degradations: degraded}, VerdictUnmeasured, ""},
		{"within grace only", Input{Pairings: []Pairing{within}, Complete: true}, VerdictClean, ""},
		{"no pairing at all", Input{Complete: true}, VerdictClean, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			report := Judge(tc.in, judgeNow)
			if report.Verdict != tc.want {
				t.Fatalf("verdict = %q, want %q (%+v)", report.Verdict, tc.want, report)
			}
			if got := report.PastSummary(); !strings.Contains(got, tc.wantPast) || (tc.wantPast == "" && got != "") {
				t.Fatalf("PastSummary() = %q, want it to hold %q", got, tc.wantPast)
			}
			if len(tc.in.Degradations) != len(report.Degradations) {
				t.Fatalf("degradations not carried verbatim: %+v", report.Degradations)
			}
		})
	}
}

// checkSpaceSyncAndJSON holds REQ-7: a never-synced space reads
// null in JSON and "never synced" in text, a synced one carries its last sync,
// and empty collections encode as [] rather than null.
func checkSpaceSyncAndJSON(t *testing.T) {
	report := Judge(Input{Complete: true, Spaces: []SpaceFact{
		{Space: "fresh", LastSync: judgeNow.Add(-3 * time.Hour)},
		{Space: "never", Stale: true},
	}}, judgeNow)
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for _, key := range []string{"rows", "degradations", "spaces"} {
		if _, isList := decoded[key].([]any); !isList {
			t.Errorf("%s must encode as a list, got %#v in %s", key, decoded[key], raw)
		}
	}
	spaces := decoded["spaces"].([]any)
	if spaces[1].(map[string]any)["last_sync"] != nil {
		t.Errorf("a never-synced space must read null last_sync: %s", raw)
	}
	text := strings.Join(report.Lines(), "\n")
	for _, want := range []string{"space fresh: last sync 2026-12-13T09:00:00Z (3h ago)", "space never: never synced"} {
		if !strings.Contains(text, want) {
			t.Errorf("Lines() lacks %q:\n%s", want, text)
		}
	}
}

// checkParseGrace holds the one grammar of the key: whole days, 0 to
// 3650; everything else is an error, and only an absent key is "not declared".
func checkParseGrace(t *testing.T) {
	valid := map[string]any{"zero": 0, "thirty": 30, "max": 3650, "int64": int64(7), "uint64": uint64(9)}
	for name, raw := range valid {
		days, declared, err := ParseGrace(raw)
		if err != nil || !declared {
			t.Errorf("%s: ParseGrace(%v) = %d, %v, %v; want declared and no error", name, raw, days, declared, err)
		}
	}
	invalid := map[string]any{"negative": -1, "over the bound": 3651, "string": "30", "float": 1.5, "bool": true, "null": nullGrace{}, "huge": uint64(1 << 40)}
	for name, raw := range invalid {
		if _, declared, err := ParseGrace(raw); err == nil || !declared {
			t.Errorf("%s: ParseGrace(%v) = declared %v, err %v; want an error that still counts as declared", name, raw, declared, err)
		}
	}
	if days, declared, err := ParseGrace(nil); declared || err != nil || days != 0 {
		t.Errorf("ParseGrace(nil) = %d, %v, %v; want absent", days, declared, err)
	}
	if got := GraceValue(map[string]any{}); got != nil {
		t.Errorf("GraceValue of an absent key = %v, want nil", got)
	}
	if _, _, err := ParseGrace(GraceValue(map[string]any{GraceKey: nil})); err == nil {
		t.Error("a present key with a null value must be refused, not read as absent")
	}
}

// TestJudgeLagRows is the single entry the acceptance row names; each property
// is its own parallel subtest.
func TestJudgeLagRows(t *testing.T) {
	t.Parallel()
	for name, check := range map[string]func(*testing.T){
		"states":     checkStates,
		"both sides": checkBothSidesFromOneInput,
		"precedence": checkVerdictPrecedence,
		"sync":       checkSpaceSyncAndJSON,
		"grammar":    checkParseGrace,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			check(t)
		})
	}
}
