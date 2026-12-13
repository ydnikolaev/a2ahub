// size: medium: one git fixture space with publish events at known times
package cache

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ydnikolaev/a2ahub/internal/contractlag"
)

var lagBase = time.Date(2026, 7, 1, 8, 0, 0, 0, time.UTC)

// lagContract commits one contract descriptor under axon with the given extra
// frontmatter and returns nothing: its publish events are the caller's.
func lagContract(fx *fixtureSpace, slug string, extra map[string]any) string {
	id := "XC-axon-" + slug
	fields := map[string]any{
		"schema": "envelope/v1", "id": id, "type": "contract", "title": slug,
		"space": "fixture-space", "from": "axon", "to": []string{"seomatrix"},
		"actor": map[string]any{"kind": "agent", "name": "axon-bot"}, "created": fxAt(lagBase),
		"category": "api", "priority": "p2", "blocking": false, "classification": "internal",
		"version": "2.0.0", "schema_format": "json-schema-2020-12", "compat_policy": "strict-semver",
	}
	for key, value := range extra {
		fields[key] = value
	}
	fx.commitArtifact("axon/provides/"+slug+"/contract.md", fields, "The "+slug+" contract.")
	return id
}

func lagEvent(fx *fixtureSpace, seed int, id, transition, ver string, at time.Time) {
	ev := evt(id, transition, "axon", at)
	ev["version"] = ver
	fx.commitEvent("axon", fxULID(seed), ev)
}

// lagWorld is the shared world: axon provides two contracts, each with v1 and v2
// out (v2 ten days after v1), seomatrix pins major 1 of both. ingest declares a
// thirty-day grace; legacy declares none and its v1 is deprecated.
func lagWorld(t *testing.T) *fixtureSpace {
	t.Helper()
	fx := newFixtureSpace(t, fixtureParticipant{System: "axon"}, fixtureParticipant{System: "seomatrix"})
	ingest := lagContract(fx, "ingest", map[string]any{"x_lag_grace_days": 30})
	lagEvent(fx, 930, ingest, "publish", "1.0.0", lagBase)
	lagEvent(fx, 931, ingest, "publish", "2.0.0", lagBase.Add(10*24*time.Hour))
	legacy := lagContract(fx, "legacy", nil)
	lagEvent(fx, 932, legacy, "publish", "1.0.0", lagBase)
	lagEvent(fx, 933, legacy, "publish", "2.0.0", lagBase.Add(11*24*time.Hour))
	lagEvent(fx, 934, legacy, "deprecate", "1.0.0", lagBase.Add(12*24*time.Hour))
	fxMkdirAll(t, filepath.Join(fx.dir, "seomatrix"))
	fxWriteFile(t, filepath.Join(fx.dir, "seomatrix", "consumes.yaml"),
		"schema: consumes/v1\nsystem: seomatrix\ndependencies:\n"+
			"  - contract: XC-axon-ingest\n    major: 1\n    since: \"2026-01-01\"\n"+
			"  - contract: XC-axon-legacy\n    major: 1\n    since: \"2026-01-01\"\n")
	fxCommitAndPush(t, fx.dir, "fixture: seomatrix consumes both")
	return fx
}

// lagBeside is a directory next to the fixture's clone, inside the same temp
// root, so the test builds no temp world of its own.
func lagBeside(t *testing.T, fx *fixtureSpace, name string) string {
	t.Helper()
	dir := filepath.Join(filepath.Dir(fx.dir), name)
	fxMkdirAll(t, dir)
	return dir
}

func lagStore(t *testing.T, fx *fixtureSpace, own string, now time.Time, extra ...SpaceMirror) *Store {
	t.Helper()
	mirrors := append([]SpaceMirror{{SpaceID: "sp1", Dir: fx.dir, Manifest: mustManifest(t, fx)}}, extra...)
	return NewStore(own, "", mirrors, func() time.Time { return now }, 0)
}

func lagRow(t *testing.T, report contractlag.Report, side, contract string) contractlag.Row {
	t.Helper()
	for _, row := range report.Rows {
		if row.Side == side && row.Contract == contract {
			return row
		}
	}
	t.Fatalf("no %s row for %s in %+v", side, contract, report.Rows)
	return contractlag.Row{}
}

// lagCase is the one world the subtests below read, and the dates it is read at.
type lagCase struct {
	fx          *fixtureSpace
	never       SpaceMirror
	now         time.Time
	v2Published time.Time
	lastSync    time.Time
}

func (c lagCase) lag(t *testing.T, own string, now time.Time, extra ...SpaceMirror) contractlag.Report {
	t.Helper()
	report, err := lagStore(t, c.fx, own, now, extra...).ContractLag(context.Background())
	if err != nil {
		t.Fatalf("ContractLag: %v", err)
	}
	return report
}

func (c lagCase) consumerSidePast(t *testing.T) {
	report := c.lag(t, "seomatrix", c.now, c.never)
	row := lagRow(t, report, contractlag.SideConsumer, "XC-axon-ingest")
	if row.GraceState != contractlag.GracePast || row.AboveSince != fxAt(c.v2Published) ||
		row.GraceDays == nil || *row.GraceDays != 30 || row.GraceEnds != fxAt(c.v2Published.Add(30*24*time.Hour)) {
		t.Fatalf("ingest consumer row = %+v, want past, above %s, 30 days", row, fxAt(c.v2Published))
	}
	if row.Consumer != "seomatrix" || row.Provider != "axon" || row.PinnedMajor != 1 || row.LatestVersion != "2.0.0" || row.LatestMajor != 2 {
		t.Fatalf("ingest consumer row lost its pairing: %+v", row)
	}
	if report.Verdict != contractlag.VerdictObjections || report.Past != 1 || !report.Complete {
		t.Fatalf("report = %+v, want objections with one past row over a complete read", report)
	}
	for _, row := range report.Rows {
		if row.Side != contractlag.SideConsumer {
			t.Fatalf("seomatrix provides nothing, yet a %s row exists: %+v", row.Side, row)
		}
	}
}

func (c lagCase) deprecatedPinCounts(t *testing.T) {
	projection, err := lagStore(t, c.fx, "seomatrix", c.now).ContractDependencies(context.Background())
	if err != nil {
		t.Fatalf("ContractDependencies: %v", err)
	}
	var drift string
	for _, edge := range projection.Edges {
		if edge.Contract == "XC-axon-legacy" {
			drift = edge.Drift
		}
	}
	if drift != DependencyDriftDeprecated {
		t.Fatalf("the world is wrong: legacy drift = %q, want deprecated (a `behind` filter would miss it)", drift)
	}
	if row := lagRow(t, c.lag(t, "seomatrix", c.now), contractlag.SideConsumer, "XC-axon-legacy"); row.GraceState != contractlag.GraceNone {
		t.Fatalf("legacy row = %+v, want no grace declared", row)
	}
}

func (c lagCase) providerSide(t *testing.T) {
	report := c.lag(t, "axon", c.now)
	row := lagRow(t, report, contractlag.SideProvider, "XC-axon-ingest")
	if row.Consumer != "seomatrix" || row.GraceState != contractlag.GracePast {
		t.Fatalf("provider row = %+v, want seomatrix past grace", row)
	}
	for _, row := range report.Rows {
		if row.Side != contractlag.SideProvider {
			t.Fatalf("axon consumes nothing, yet a %s row exists: %+v", row.Side, row)
		}
	}
}

func (c lagCase) withinGrace(t *testing.T) {
	report := c.lag(t, "seomatrix", c.v2Published.Add(24*time.Hour))
	if row := lagRow(t, report, contractlag.SideConsumer, "XC-axon-ingest"); row.GraceState != contractlag.GraceWithin {
		t.Fatalf("ingest row = %+v, want within", row)
	}
	if report.Verdict != contractlag.VerdictClean {
		t.Fatalf("verdict = %q, want clean", report.Verdict)
	}
}

func (c lagCase) spaceSyncFacts(t *testing.T) {
	report := c.lag(t, "seomatrix", c.now, c.never)
	if len(report.Spaces) != 2 {
		t.Fatalf("spaces = %+v, want sp1 and never", report.Spaces)
	}
	synced, unsynced := report.Spaces[0], report.Spaces[1]
	if synced.Name != "sp1" || synced.LastSync == nil || *synced.LastSync != fxAt(c.lastSync) {
		t.Fatalf("sp1 sync = %+v, want last sync %s", synced, fxAt(c.lastSync))
	}
	if unsynced.Name != "never" || unsynced.LastSync != nil || !unsynced.Stale {
		t.Fatalf("never sync = %+v, want null last sync and stale", unsynced)
	}
	if report.Source != contractlag.SourceLocalMirror {
		t.Fatalf("source = %q, want %q", report.Source, contractlag.SourceLocalMirror)
	}
}

func (c lagCase) unreadableRegistry(t *testing.T) {
	broken := newFixtureSpace(t, fixtureParticipant{System: "axon"}, fixtureParticipant{System: "seomatrix"})
	fxMkdirAll(t, filepath.Join(broken.dir, "seomatrix"))
	fxWriteFile(t, filepath.Join(broken.dir, "seomatrix", "consumes.yaml"), "schema: [\n")
	fxCommitAndPush(t, broken.dir, "fixture: malformed registry")
	report, err := lagStore(t, broken, "seomatrix", c.now).ContractLag(context.Background())
	if err != nil {
		t.Fatalf("ContractLag: %v", err)
	}
	if report.Complete || report.Verdict != contractlag.VerdictUnmeasured || len(report.Degradations) != 1 {
		t.Fatalf("report = %+v, want incomplete, unmeasured, one degradation", report)
	}
}

// TestStoreContractLag is the acceptance row for the cache read: both sides of
// one pairing come out of the mirror, the date is the publish event's own time,
// a deprecated pin counts as lag, and an unreadable registry makes the read
// unmeasured.
func TestStoreContractLag(t *testing.T) {
	t.Parallel()
	fx := lagWorld(t)
	c := lagCase{
		fx:          fx,
		never:       SpaceMirror{SpaceID: "never", Dir: lagBeside(t, fx, "never")},
		now:         lagBase.Add(50 * 24 * time.Hour),
		v2Published: lagBase.Add(10 * 24 * time.Hour),
		lastSync:    lagBase.Add(49 * 24 * time.Hour),
	}
	fetchHead := filepath.Join(fx.dir, ".git", "FETCH_HEAD")
	fxWriteFile(t, fetchHead, "")
	if err := os.Chtimes(fetchHead, c.lastSync, c.lastSync); err != nil {
		t.Fatalf("set the mirror's last sync: %v", err)
	}
	for name, run := range map[string]func(*testing.T){
		"consumer side, past grace, dated by the v2 publish event":          c.consumerSidePast,
		"a deprecated pin with a newer major out is a row":                  c.deprecatedPinCounts,
		"provider side is found by canonical system":                        c.providerSide,
		"before the grace ends the pairing is within and the read is clean": c.withinGrace,
		"spaces carry their sync facts, never-synced as null":               c.spaceSyncFacts,
		"an unreadable registry is an unmeasured read, not a clean one":     c.unreadableRegistry,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			run(t)
		})
	}
}
