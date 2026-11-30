package cache

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ydnikolaev/a2ahub/internal/space"
)

// gitSpy records every git command the projection layer runs, so a test can
// say what a warm read did NOT spawn.
type gitSpy struct {
	mu    sync.Mutex
	calls [][]string
}

func (g *gitSpy) run(ctx context.Context, dir string, args ...string) (string, error) {
	g.mu.Lock()
	g.calls = append(g.calls, append([]string(nil), args...))
	g.mu.Unlock()
	return runGitOutput(ctx, dir, args...)
}

func (g *gitSpy) reset() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = nil
}

// sub returns every recorded call of git subcommand name.
func (g *gitSpy) sub(name string) [][]string {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out [][]string
	for _, c := range g.calls {
		if len(c) > 0 && c[0] == name {
			out = append(out, c)
		}
	}
	return out
}

// projFixture is a rich space plus a cache dir and a git spy: enough history
// that the projection has something to get wrong.
type projFixture struct {
	t        *testing.T
	fx       *fixtureSpace
	manifest space.Manifest
	cacheDir string
	spy      *gitSpy
	now      time.Time
}

const projectionTestIdentity = "test-build-1"

// newProjFixture builds a space that exercises what the codec must carry:
// an exchange with refs/notes/reason codes and a non-UTC event timestamp, a
// published contract, a deprecation that reaches a late adopter and the own
// system's own dependency, an announcement whose valid_until is past, a
// string-valued `to`, and a file the walk reports as skipped.
func newProjFixture(t *testing.T) *projFixture {
	t.Helper()
	fx := newFixtureSpace(t, fixtureParticipant{System: "axon"}, fixtureParticipant{System: "beta"}, fixtureParticipant{System: "seomatrix"})
	base := time.Date(2026, 7, 1, 8, 0, 0, 0, time.UTC)
	plus3 := time.FixedZone("", 3*3600)

	// exchange: question -> acknowledge -> accept -> respond(+response)
	threadID, parentID, responseID := "thread:axon-20260701-pj01", "XW-axon-20260701-pq1", "XS-seomatrix-20260701-pr1"
	fx.commitArtifact("axon/exchanges/"+parentID+".md", twWorkRequest(parentID, "question", "axon", []string{"seomatrix"}, threadID, base), "body")
	fx.commitEvent("axon", fxULID(1), evt(parentID, "submit", "axon", base))
	ack := evt(parentID, "acknowledge", "seomatrix", base.Add(10*time.Minute))
	ack["at"] = base.Add(10 * time.Minute).In(plus3).Format(time.RFC3339) // a non-Z offset: time.Parse yields a fixed zone
	ack["note"] = "looking"
	fx.commitEvent("seomatrix", fxULID(2), ack)
	acc := evt(parentID, "accept", "seomatrix", base.Add(20*time.Minute))
	acc["refs"] = []map[string]any{{"ref": parentID + "#sha256:deadbeef", "note": "evidence"}}
	acc["reason_code"] = "accepted-as-scoped"
	fx.commitEvent("seomatrix", fxULID(3), acc)
	fx.commitArtifactAndEvent("seomatrix/exchanges/"+responseID+".md",
		twResponse(responseID, parentID, "seomatrix", "axon", threadID, base.Add(25*time.Minute)), "resp body",
		"seomatrix", fxULID(4), evt(parentID, "respond", "seomatrix", base.Add(30*time.Minute)))

	// contract + deprecation reaching a late adopter and the own system
	contractID := "XC-seomatrix-widget"
	fx.commitArtifact("seomatrix/provides/widget/contract.md", odContractFields(contractID, "seomatrix", nil, base), "contract body")
	pub := evt(contractID, "publish", "seomatrix", base.Add(time.Hour))
	pub["version"] = "1.0.0"
	fx.commitEvent("seomatrix", fxULID(5), pub)
	depID := "XA-seomatrix-20260701-dep"
	fx.commitArtifact("seomatrix/announcements/"+depID+".md",
		deprecationAnnouncement(depID, "seomatrix", contractID+"@1.0.0", []string{"beta"}), "sunset")
	fx.commitEvent("seomatrix", fxULID(6), evt(depID, "publish", "seomatrix", base.Add(2*time.Hour)))
	fxWriteConsumes(t, fx, "axon", contractID, 1)
	fxWriteConsumes(t, fx, "beta", contractID, 1)

	// an announcement past its valid_until, `to` as a bare string
	expiredID := "XA-axon-20260701-exp"
	fx.commitArtifact("axon/announcements/"+expiredID+".md", map[string]any{
		"schema": "envelope/v1", "id": expiredID, "type": "announcement", "title": "time-boxed",
		"space": "fixture-space", "from": "axon", "to": "beta",
		"actor":   map[string]any{"kind": "agent", "name": "axon-bot"},
		"created": fxAt(base), "priority": "p2", "blocking": false, "classification": "internal",
		"valid_until": "2026-07-02T00:00:00Z",
	}, "expires")
	fx.commitEvent("axon", fxULID(7), evt(expiredID, "publish", "axon", base.Add(3*time.Hour)))

	// a document the walk cannot decode
	fxWriteFile(t, filepath.Join(fx.dir, "axon", "exchanges", "broken.md"), "no frontmatter at all\n")
	fxCommitAndPush(t, fx.dir, "fixture: undecodable file")

	return &projFixture{
		t: t, fx: fx, manifest: mustManifest(t, fx), cacheDir: t.TempDir(), spy: &gitSpy{},
		now: time.Date(2026, 8, 1, 9, 0, 0, 0, time.UTC),
	}
}

// store is a Store over the fixture whose projection layer logs through the spy
// and carries a fixed identity (a test binary cannot change its own).
func (p *projFixture) store(own string) *Store {
	p.t.Helper()
	s := NewStore(own, p.cacheDir, []SpaceMirror{{SpaceID: "sp1", Dir: p.fx.dir, Manifest: p.manifest}}, func() time.Time { return p.now }, 0)
	s.proj.identity = projectionTestIdentity
	s.proj.git = p.spy.run
	return s
}

// fresh is what buildIndex answers with no projection involved.
func (p *projFixture) fresh(own string) ([]foldedArtifact, []SkippedFile) {
	p.t.Helper()
	fa, sk, err := buildIndex(context.Background(), "sp1", p.fx.dir, own, p.manifest)
	if err != nil {
		p.t.Fatalf("buildIndex: %v", err)
	}
	return fa, sk
}

func (p *projFixture) path() string {
	return filepath.Join(p.cacheDir, "index", "sp1.proj")
}

func (p *projFixture) head() string {
	p.t.Helper()
	h, err := mirrorHead(context.Background(), p.fx.dir)
	if err != nil {
		p.t.Fatalf("mirrorHead: %v", err)
	}
	return h
}

// project runs the one entry point as s would.
func (p *projFixture) project(s *Store) ([]foldedArtifact, []SkippedFile) {
	p.t.Helper()
	fa, sk, err := s.projectedIndex(context.Background(), "sp1", p.fx.dir, "", p.manifest)
	if err != nil {
		p.t.Fatalf("projectedIndex: %v", err)
	}
	return fa, sk
}

func requireSameIndex(t *testing.T, label string, gotFA []foldedArtifact, gotSK []SkippedFile, wantFA []foldedArtifact, wantSK []SkippedFile) {
	t.Helper()
	if len(gotFA) != len(wantFA) {
		t.Fatalf("%s: %d artifacts, want %d", label, len(gotFA), len(wantFA))
	}
	for i := range wantFA {
		if !reflect.DeepEqual(gotFA[i], wantFA[i]) {
			t.Fatalf("%s: artifact %d (%s) differs from a fresh build:\n got: %#v\nwant: %#v", label, i, wantFA[i].Env.ID, gotFA[i], wantFA[i])
		}
	}
	if !reflect.DeepEqual(gotSK, wantSK) {
		t.Fatalf("%s: skips %#v, want %#v", label, gotSK, wantSK)
	}
}

// TestProjection_FixtureIsRich keeps the equality tests honest: each fact the
// codec must carry is present in the fixture's fresh build, so a codec that
// dropped it could not hide behind an empty field.
func TestProjection_FixtureIsRich(t *testing.T) {
	t.Parallel()
	p := newProjFixture(t)
	fa, sk := p.fresh("axon")
	if len(sk) == 0 {
		t.Error("fixture has no skipped file")
	}
	var lateAdopters, ownDep, refs, nonUTC, toString, toSlice, response, contract, notes, reasons bool
	for _, a := range fa {
		lateAdopters = lateAdopters || len(a.registryLateAdopters) > 0
		ownDep = ownDep || a.DeprecatesMyDependency
		refs = refs || len(a.EventRefs) > 0
		_, isStr := a.Env.To.(string)
		_, isSlice := a.Env.To.([]any)
		toString, toSlice = toString || isStr, toSlice || isSlice
		response = response || a.Env.Type == "response"
		contract = contract || a.Env.Type == "contract"
		for _, at := range a.EventAt {
			nonUTC = nonUTC || at.Location() != time.UTC
		}
		for range a.EventNotes {
			notes = true
		}
		for range a.EventReasonCodes {
			reasons = true
		}
	}
	for name, ok := range map[string]bool{
		"registryLateAdopters": lateAdopters, "DeprecatesMyDependency": ownDep, "event refs": refs,
		"non-UTC event time": nonUTC, "string `to`": toString, "list `to`": toSlice, "response": response,
		"contract": contract, "event note": notes, "reason code": reasons,
	} {
		if !ok {
			t.Errorf("fixture lacks %s", name)
		}
	}
}

// TestProjection_ColdAndWarmEqualAFreshBuild is the equality gate: what the
// projection hands out — on the build that wrote it and on the read that
// consumed it — deep-equals a fresh buildIndex, unexported fields included.
func TestProjection_ColdAndWarmEqualAFreshBuild(t *testing.T) {
	t.Parallel()
	p := newProjFixture(t)
	wantFA, wantSK := p.fresh("axon")
	s := p.store("axon")

	coldFA, coldSK := p.project(s)
	requireSameIndex(t, "cold", coldFA, coldSK, wantFA, wantSK)
	if _, err := os.Stat(p.path()); err != nil {
		t.Fatalf("the cold build wrote no projection: %v", err)
	}

	p.spy.reset()
	warmFA, warmSK := p.project(s)
	requireSameIndex(t, "warm", warmFA, warmSK, wantFA, wantSK)
	if n := len(p.spy.sub("log")); n != 0 {
		t.Fatalf("warm read ran %d `git log`, want 0", n)
	}
}

// TestProjection_EveryFormerCallerIsServed drives each of the four callers
// that used to call buildIndex themselves, on a warm projection, and checks
// the answer equals the one a cache-less Store computes.
func TestProjection_EveryFormerCallerIsServed(t *testing.T) {
	t.Parallel()
	p := newProjFixture(t)
	ctx := context.Background()

	// The cache-less reference: cacheDir "" disables the disk layer.
	ref := NewStore("axon", "", []SpaceMirror{{SpaceID: "sp1", Dir: p.fx.dir, Manifest: p.manifest}}, func() time.Time { return p.now }, 0)
	refIdx, refSkips, err := ref.index(ctx)
	if err != nil {
		t.Fatalf("reference index: %v", err)
	}
	refEvidence, err := ref.OperationalEvidence(ctx)
	if err != nil {
		t.Fatalf("reference OperationalEvidence: %v", err)
	}

	candidate := waitCandidate{Space: "sp1", ULID: fxULID(3), ActorSystem: "seomatrix", Transition: "accept", Subject: "XW-axon-20260701-pq1"}
	judge := func(st *Store) judgement {
		w := NewWaiter(st)
		w.req = WaitRequest{Selector: WaitSelector{Kind: WaitMine}, Notify: func(string) {}}
		wt := &spaceWatch{idx: 0, sm: st.spaceMirrorsSnapshot()[0]}
		got, jerr := w.selectWithIndex(ctx, wt, []waitCandidate{candidate}, judgement{})
		if jerr != nil {
			t.Fatalf("selectWithIndex: %v", jerr)
		}
		return got
	}
	wantJudge := judge(ref) // before the tree is touched below

	// Warm the projection once; every read below must be served from it.
	p.project(p.store("axon"))
	p.spy.reset()

	// Phase A: each caller, on a Store of its own (no in-process memo), answers
	// exactly as the cache-less reference does, with no `git log`.
	s := p.store("axon")
	idx, skips, err := s.index(ctx)
	if err != nil {
		t.Fatalf("index: %v", err)
	}
	if !reflect.DeepEqual(idx, refIdx) || !reflect.DeepEqual(skips, refSkips) {
		t.Fatal("Store.index over a projection differs from a cache-less Store")
	}
	expired := false
	for _, a := range idx["sp1"] {
		expired = expired || a.expired
	}
	if !expired {
		t.Error("no artifact carries the expired overlay: it must be applied AFTER the read, from the Store's clock")
	}
	ev, err := s.OperationalEvidence(ctx)
	if err != nil {
		t.Fatalf("OperationalEvidence: %v", err)
	}
	if !reflect.DeepEqual(ev, refEvidence) {
		t.Fatalf("OperationalEvidence over a projection differs:\n got: %#v\nwant: %#v", ev, refEvidence)
	}
	if got := judge(s); !reflect.DeepEqual(got, wantJudge) {
		t.Fatalf("selectWithIndex over a projection differs:\n got: %#v\nwant: %#v", got, wantJudge)
	}
	if n := len(p.spy.sub("log")); n != 0 {
		t.Fatalf("index, operational evidence and wait together ran %d `git log` on a warm projection, want 0", n)
	}

	// Phase B proves the answers above came FROM THE PROJECTION and not from a
	// caller that still walks the tree itself (the git spy cannot see one: it
	// only wraps the projector's own commands). Rewrite the stored projection
	// under its own key with two artifacts dropped. A caller that reads the
	// projection now answers differently from the reference; one that re-walks
	// the mirror would still equal it.
	p.dropFromProjection("XC-seomatrix-widget", "XW-axon-20260701-pq1")
	s2 := p.store("axon")
	idx2, _, err := s2.index(ctx)
	if err != nil {
		t.Fatalf("index (tampered): %v", err)
	}
	if reflect.DeepEqual(idx2, refIdx) {
		t.Error("Store.index did not read the stored projection")
	}
	ev2, err := s2.OperationalEvidence(ctx)
	if err != nil {
		t.Fatalf("OperationalEvidence (tampered): %v", err)
	}
	if reflect.DeepEqual(ev2, refEvidence) {
		t.Error("OperationalEvidence did not read the stored projection")
	}
	if got := judge(s2); reflect.DeepEqual(got, wantJudge) {
		t.Error("the wait selection did not read the stored projection")
	}

	// 4. BuildNotifyIndex has no Store and no cache dir: it reads the same
	// entry point with the disk layer off, so it neither reads nor writes one.
	before, _ := os.ReadFile(p.path())
	if _, _, err := BuildNotifyIndex(ctx, "sp1", p.fx.dir, p.manifest, p.now); err != nil {
		t.Fatalf("BuildNotifyIndex: %v", err)
	}
	after, _ := os.ReadFile(p.path())
	if string(before) != string(after) {
		t.Error("BuildNotifyIndex touched the projection file")
	}
}

// TestProjection_KeyChangeIsAMiss: a different own system, an edited manifest
// or a different build each rebuild (a full `git log`) instead of answering
// from a projection built for something else — and each answer still equals a
// fresh build for what was asked.
func TestProjection_KeyChangeIsAMiss(t *testing.T) {
	t.Parallel()
	p := newProjFixture(t)
	ctx := context.Background()
	s := p.store("axon")
	p.project(s)

	requireMiss := func(label string, run func() ([]foldedArtifact, []SkippedFile), wantFA []foldedArtifact, wantSK []SkippedFile) {
		t.Helper()
		p.spy.reset()
		fa, sk := run()
		requireSameIndex(t, label, fa, sk, wantFA, wantSK)
		logs := p.spy.sub("log")
		if len(logs) != 1 {
			t.Fatalf("%s: %d `git log`, want exactly 1 (a rebuild)", label, len(logs))
		}
		for _, a := range logs[0] {
			if strings.Contains(a, "..") {
				t.Fatalf("%s: a miss on another key must rebuild the order in full, got an incremental log %v", label, logs[0])
			}
		}
	}

	beta := p.store("beta")
	betaFA, betaSK := p.fresh("beta")
	requireMiss("other own system", func() ([]foldedArtifact, []SkippedFile) { return p.project(beta) }, betaFA, betaSK)

	wantAxonFA, wantAxonSK := p.fresh("axon")
	requireMiss("own system back", func() ([]foldedArtifact, []SkippedFile) { return p.project(s) }, wantAxonFA, wantAxonSK)

	edited := p.manifest
	edited.MinBinaryVersion = "9.9.9"
	editedFA, editedSK, err := buildIndex(ctx, "sp1", p.fx.dir, "axon", edited)
	if err != nil {
		t.Fatalf("buildIndex(edited): %v", err)
	}
	requireMiss("edited manifest", func() ([]foldedArtifact, []SkippedFile) {
		fa, sk, err := s.projectedIndex(ctx, "sp1", p.fx.dir, "", edited)
		if err != nil {
			t.Fatalf("projectedIndex: %v", err)
		}
		return fa, sk
	}, editedFA, editedSK)
	// the edited manifest overwrote the stored projection: asking with the
	// original manifest is a miss again.
	requireMiss("original manifest back", func() ([]foldedArtifact, []SkippedFile) { return p.project(s) }, wantAxonFA, wantAxonSK)

	s.proj.identity = "test-build-2"
	requireMiss("other binary", func() ([]foldedArtifact, []SkippedFile) { return p.project(s) }, wantAxonFA, wantAxonSK)

	// and the same key hits again.
	p.spy.reset()
	p.project(s)
	if n := len(p.spy.sub("log")); n != 0 {
		t.Fatalf("an unchanged key ran %d `git log`, want 0", n)
	}
}

// TestProjection_UnwritableCacheIsNotAnError: a projection that cannot be
// stored is not a read failure. The answer is the fresh build, no error.
func TestProjection_UnwritableCacheIsNotAnError(t *testing.T) {
	t.Parallel()
	p := newProjFixture(t)
	// A regular file where the projection directory belongs: MkdirAll fails
	// whatever the uid, which a chmod would not guarantee.
	if err := os.WriteFile(filepath.Join(p.cacheDir, "index"), []byte("in the way"), 0o644); err != nil {
		t.Fatal(err)
	}
	wantFA, wantSK := p.fresh("axon")
	s := p.store("axon")
	fa, sk := p.project(s)
	requireSameIndex(t, "unwritable", fa, sk, wantFA, wantSK)
	// and every later read still answers.
	fa, sk = p.project(s)
	requireSameIndex(t, "unwritable, again", fa, sk, wantFA, wantSK)
}

// TestProjection_NoCacheDirMeansNoDiskLayer: the doctor's cache-less Store
// must never write beside the process's working directory.
func TestProjection_NoCacheDirMeansNoDiskLayer(t *testing.T) {
	t.Parallel()
	s := NewStore("axon", "", nil, time.Now, 0)
	if s.proj.enabled() {
		t.Fatal("a Store with no cache dir has the disk layer enabled")
	}
	if got := (&projector{identity: "x"}).enabled(); got {
		t.Fatal("a projector with no dir is enabled")
	}
	if got := (&projector{dir: t.TempDir()}).enabled(); got {
		t.Fatal("a projector with no build identity is enabled")
	}
}

// TestProjection_SpaceIDCannotEscapeTheDirectory: a space id that is not a
// plain file name is hashed, never joined.
func TestProjection_SpaceIDCannotEscapeTheDirectory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pr := &projector{dir: dir, identity: "x"}
	for _, id := range []string{"../../etc/passwd", "a/b", "..", ".", "", "sp 1"} {
		if got := pr.projectionPath(id); filepath.Dir(got) != dir {
			t.Errorf("projectionPath(%q) = %q, escapes %q", id, got, dir)
		}
	}
	if got, want := pr.projectionPath("devkit"), filepath.Join(dir, "devkit.proj"); got != want {
		t.Errorf("projectionPath(devkit) = %q, want %q", got, want)
	}
}

// TestProcessBuildIdentity_IsStableAndNonEmpty: the identity the production
// Store keys on exists for a test binary (so the layer is on) and does not
// move within a process.
func TestProcessBuildIdentity_IsStableAndNonEmpty(t *testing.T) {
	t.Parallel()
	a, b := processBuildIdentity(), processBuildIdentity()
	if a == "" || a != b {
		t.Fatalf("identity %q then %q", a, b)
	}
	if !strings.Contains(a, "exe=") {
		t.Errorf("identity %q does not carry the executable's size and mtime", a)
	}
}

// addEvents commits k more events on the fixture's current branch, one commit
// each, and returns the new HEAD.
func (p *projFixture) addEvents(k, seedFrom int) string {
	p.t.Helper()
	base := time.Date(2026, 9, 1, 8, 0, 0, 0, time.UTC)
	for i := 0; i < k; i++ {
		id := "XA-axon-2026090" + string(rune('1'+seedFrom+i)) + "-n"
		p.fx.commitArtifact("axon/announcements/"+id+".md", map[string]any{
			"schema": "envelope/v1", "id": id, "type": "announcement", "title": "later " + id,
			"space": "fixture-space", "from": "axon", "to": []string{"beta"},
			"actor":   map[string]any{"kind": "agent", "name": "axon-bot"},
			"created": fxAt(base), "priority": "p2", "blocking": false, "classification": "internal",
		}, "later")
		p.fx.commitEvent("axon", fxULID(100+seedFrom+i), evt(id, "publish", "axon", base.Add(time.Duration(i)*time.Minute)))
	}
	return p.head()
}

// git runs a git command in the fixture's working clone (the mirror).
func (p *projFixture) git(args ...string) { p.t.Helper(); fxRunGit(p.t, p.fx.dir, args...) }

// incrementalLogs returns the `git log` calls that walked only a range.
func rangedLogs(calls [][]string) (ranged, full [][]string) {
	for _, c := range calls {
		isRange := false
		for _, a := range c {
			if strings.Contains(a, "..") {
				isRange = true
			}
		}
		if isRange {
			ranged = append(ranged, c)
		} else {
			full = append(full, c)
		}
	}
	return ranged, full
}

// TestProjection_ShortRangedLogFallsBackToFull: when the incremental log does
// not account for every commit the chain says it covers (a parse that lost a
// commit), the extension is refused and the order is rebuilt from the full log
// — a short order would hand out wrong Seq values from a file that looked fine.
func TestProjection_ShortRangedLogFallsBackToFull(t *testing.T) {
	t.Parallel()
	p := newProjFixture(t)
	p.project(p.store("axon"))
	p.addEvents(2, 0)

	s := p.store("axon")
	s.proj.git = func(ctx context.Context, dir string, args ...string) (string, error) {
		out, err := p.spy.run(ctx, dir, args...)
		ranged := len(args) > 0 && args[0] == "log"
		for _, a := range args {
			if ranged && strings.Contains(a, "..") {
				if i := strings.LastIndex(out, "\x02"); i >= 0 {
					return out[:i], err // drop the newest commit from the ranged log
				}
			}
		}
		return out, err
	}
	p.spy.reset()
	fa, sk := p.project(s)
	wantFA, wantSK := p.fresh("axon")
	requireSameIndex(t, "short ranged log", fa, sk, wantFA, wantSK)
	ranged, full := rangedLogs(p.spy.sub("log"))
	if len(ranged) != 1 || len(full) != 1 {
		t.Fatalf("logs: %d ranged, %d full, want the ranged one refused and one full log", len(ranged), len(full))
	}
}

// TestProjection_DegradedOrderIsNotPersisted: a `git log` that fails gives the
// documented degraded answer (an empty order, as before the projection), and
// that answer is never stored under a good key, where it would outlive the
// condition that caused it.
func TestProjection_DegradedOrderIsNotPersisted(t *testing.T) {
	t.Parallel()
	p := newProjFixture(t)
	s := p.store("axon")
	s.proj.git = func(ctx context.Context, dir string, args ...string) (string, error) {
		if len(args) > 0 && args[0] == "log" {
			return "", os.ErrPermission
		}
		return p.spy.run(ctx, dir, args...)
	}
	p.project(s)
	if _, err := os.Stat(p.path()); !os.IsNotExist(err) {
		t.Fatalf("a degraded build wrote a projection (stat err: %v)", err)
	}
	// and a healthy read afterwards builds and stores the real thing.
	wantFA, wantSK := p.fresh("axon")
	fa, sk := p.project(p.store("axon"))
	requireSameIndex(t, "after recovery", fa, sk, wantFA, wantSK)
	if _, err := os.Stat(p.path()); err != nil {
		t.Fatalf("the healthy build wrote no projection: %v", err)
	}
}

// TestProjection_FailedEncodeLeavesNoFile: a value the codec cannot carry is a
// write error (projectedIndex ignores it and serves the fresh build) and leaves
// neither a projection nor a temp file behind.
func TestProjection_FailedEncodeLeavesNoFile(t *testing.T) {
	t.Parallel()
	p := newProjFixture(t)
	fa := []foldedArtifact{{SpaceID: "sp1", Env: envelopeProbe{To: time.Unix(1, 0)}}}
	if err := writeProjection(p.path(), projectionKey{Head: "h"}, orderState{head: "h", seq: map[string]int64{}}, fa, nil); err == nil {
		t.Fatal("writeProjection accepted a value the codec cannot carry")
	}
	if _, err := os.Stat(p.path()); !os.IsNotExist(err) {
		t.Fatalf("a failed encode left a file behind (stat err: %v)", err)
	}
	entries, _ := os.ReadDir(filepath.Dir(p.path()))
	for _, e := range entries {
		t.Errorf("leftover entry %s", e.Name())
	}
}

// TestProjection_MirrorThatDiffersFromHeadAnswersAsItself: buildIndex reads
// the working tree, so a mirror with a file added, edited or deleted without a
// commit (a funnel write in flight; internal/e2e's blocked_by_owner script
// seeds mirror files exactly so) is a different input from the clean checkout
// at the same HEAD. Its answer equals a fresh build of THAT tree, never the
// clean projection's; and once the tree is clean again the clean projection
// is what is read.
func TestProjection_MirrorThatDiffersFromHeadAnswersAsItself(t *testing.T) {
	t.Parallel()
	for name, dirty := range map[string]func(p *projFixture) (undo func()){
		"untracked file": func(p *projFixture) func() {
			f := filepath.Join(p.fx.dir, "axon", "exchanges", "scratch.md")
			fxWriteFile(p.t, f, "not committed\n")
			return func() { _ = os.Remove(f) } // reason: test cleanup of a file this test created
		},
		"modified tracked file": func(p *projFixture) func() {
			rel := "axon/announcements/XA-axon-20260701-exp.md"
			f := filepath.Join(p.fx.dir, filepath.FromSlash(rel))
			raw, err := os.ReadFile(f)
			if err != nil {
				p.t.Fatal(err)
			}
			fxWriteFile(p.t, f, string(raw)+"edited after the commit\n")
			return func() { p.git("checkout", "--", rel) }
		},
		"deleted tracked file": func(p *projFixture) func() {
			f := filepath.Join(p.fx.dir, "seomatrix", "provides", "widget", "contract.md")
			if err := os.Remove(f); err != nil {
				p.t.Fatal(err)
			}
			return func() { p.git("checkout", "--", "seomatrix/provides/widget/contract.md") }
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newProjFixture(t)
			cleanFA, cleanSK := p.fresh("axon")
			p.project(p.store("axon")) // the clean projection exists first

			undo := dirty(p)
			dirtyFA, dirtySK := p.fresh("axon")
			if reflect.DeepEqual(dirtyFA, cleanFA) && reflect.DeepEqual(dirtySK, cleanSK) {
				t.Fatal("the edit changed nothing a build can see; the test would prove nothing")
			}
			p.spy.reset()
			fa, sk := p.project(p.store("axon"))
			requireSameIndex(t, "dirty mirror", fa, sk, dirtyFA, dirtySK)
			if n := len(p.spy.sub("log")); n != 0 {
				t.Errorf("same HEAD, other files: %d `git log`, want 0 (the stored order still holds)", n)
			}

			undo()
			fa, sk = p.project(p.store("axon"))
			requireSameIndex(t, "clean again", fa, sk, cleanFA, cleanSK)
		})
	}
}

// TestProjection_HeadMovedDuringBuildIsNotStored: the key was taken from a HEAD
// the build no longer ran against.
func TestProjection_HeadMovedDuringBuildIsNotStored(t *testing.T) {
	t.Parallel()
	p := newProjFixture(t)
	s := p.store("axon")
	moved := false
	s.proj.git = func(ctx context.Context, dir string, args ...string) (string, error) {
		out, err := p.spy.run(ctx, dir, args...)
		if len(args) > 0 && args[0] == "log" && !moved { // the walk is under way: a sync lands now
			moved = true
			p.addEvents(1, 0)
		}
		return out, err
	}
	p.project(s)
	if !moved {
		t.Fatal("the hook never fired")
	}
	if _, err := os.Stat(p.path()); !os.IsNotExist(err) {
		t.Fatalf("a build whose HEAD moved underneath it was persisted (stat err: %v)", err)
	}
}

// TestProjection_TreeCleanedMidBuildIsNotStored: the tree was dirty when the
// build started and clean by the time it ended, so the walk may have read
// either; the end-of-build check alone would store it.
func TestProjection_TreeCleanedMidBuildIsNotStored(t *testing.T) {
	t.Parallel()
	p := newProjFixture(t)
	scratch := filepath.Join(p.fx.dir, "axon", "exchanges", "scratch.md")
	fxWriteFile(t, scratch, "not committed\n")
	s := p.store("axon")
	cleaned := false
	s.proj.git = func(ctx context.Context, dir string, args ...string) (string, error) {
		if len(args) > 0 && args[0] == "log" && !cleaned {
			cleaned = true
			if err := os.Remove(scratch); err != nil {
				t.Errorf("remove scratch: %v", err)
			}
		}
		return p.spy.run(ctx, dir, args...)
	}
	p.project(s)
	if !cleaned {
		t.Fatal("the hook never fired")
	}
	if _, err := os.Stat(p.path()); !os.IsNotExist(err) {
		t.Fatalf("a build that started over a dirty tree was persisted (stat err: %v)", err)
	}
}

// dropFromProjection rewrites the stored projection under its own key without
// the artifacts whose id is named.
func (p *projFixture) dropFromProjection(ids ...string) {
	p.t.Helper()
	raw, err := os.ReadFile(p.path())
	if err != nil {
		p.t.Fatalf("read projection: %v", err)
	}
	st, rest, err := decodeProjectionHead(raw)
	if err != nil {
		p.t.Fatalf("decode head: %v", err)
	}
	fa, sk, err := decodeProjectionBody(rest)
	if err != nil {
		p.t.Fatalf("decode body: %v", err)
	}
	kept := fa[:0]
	for _, a := range fa {
		drop := false
		for _, id := range ids {
			drop = drop || a.Env.ID == id
		}
		if !drop {
			kept = append(kept, a)
		}
	}
	if len(kept) != len(fa)-len(ids) {
		p.t.Fatalf("dropped %d artifacts, want %d", len(fa)-len(kept), len(ids))
	}
	if err := writeProjection(p.path(), st.key, st.order, kept, sk); err != nil {
		p.t.Fatalf("rewrite projection: %v", err)
	}
}

// TestRemoveSpaceProjection: the file the projector wrote is removed under the
// same name rule (a plain id by name, any other by hash), an absent file is
// success, and another space's projection is left alone.
func TestRemoveSpaceProjection(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"sp1", "a/b ../c"} {
		t.Run(id, func(t *testing.T) {
			t.Parallel()
			cacheDir := t.TempDir()
			pr := newProjector(cacheDir)
			if err := os.MkdirAll(pr.dir, 0o755); err != nil {
				t.Fatalf("mkdir: %v", err)
			}
			mine, other := pr.projectionPath(id), pr.projectionPath("other")
			for _, f := range []string{mine, other} {
				if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
					t.Fatalf("write %s: %v", f, err)
				}
			}
			if err := RemoveSpaceProjection(cacheDir, id); err != nil {
				t.Fatalf("RemoveSpaceProjection: %v", err)
			}
			if _, err := os.Stat(mine); !os.IsNotExist(err) {
				t.Fatalf("projection %s survived, stat err = %v", mine, err)
			}
			if _, err := os.Stat(other); err != nil {
				t.Fatalf("another space's projection was touched: %v", err)
			}
			if err := RemoveSpaceProjection(cacheDir, id); err != nil {
				t.Fatalf("a second removal must be a no-op, got %v", err)
			}
		})
	}
	t.Run("absent cache dir content", func(t *testing.T) {
		t.Parallel()
		if err := RemoveSpaceProjection(t.TempDir(), "never-connected"); err != nil {
			t.Fatalf("absent = %v, want nil", err)
		}
		if err := RemoveSpaceProjection("", "sp1"); err != nil {
			t.Fatalf("empty cache dir = %v, want nil", err)
		}
	})
}
