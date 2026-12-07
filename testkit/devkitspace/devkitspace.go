// Package devkitspace generates a local space shaped like the live devkit
// space: many participants, hundreds of exchange documents, a history of
// thousands of commits with merge commits between them, and a mix of
// lifecycle events. It exists so a lifecycle move (`a2a respond`, `ack`, ...)
// and a cold read (`a2a inbox`) can be timed on a space of the size that
// reproduced a one-minute move, without a thousand `a2a submit` spawns and
// without touching a real space (federation-2026-12 spec 08).
//
// The history is written with one `git fast-import` stream, so a 2000-commit
// space builds in well under a second. Every document is rendered from the
// type's own template (internal/template), the way `a2a new` and `a2a respond`
// do, and every event has the shape the lifecycle verbs author, so the space
// validates rather than merely loads.
//
// The output is deterministic: the same Options always produce byte-identical
// commits (author/committer timestamps are derived from the seed's clock, not
// from time.Now), so a measurement can be repeated on the same repository.
package devkitspace

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ydnikolaev/a2ahub/internal/artifact"
	"github.com/ydnikolaev/a2ahub/internal/host"
	"github.com/ydnikolaev/a2ahub/internal/template"
	"github.com/ydnikolaev/a2ahub/testkit/gitfixture"
)

// SpaceID is the id the generated space is connected under.
const SpaceID = "devkit"

// OwnSystem is the participant that acts in the measurements (the project's
// own system). Respond targets are addressed to it.
const OwnSystem = "axon"

// participants are the 16 systems of the generated space, OwnSystem first.
// Ids obey artifact's system grammar (lowercase alphanumerics only).
var participants = []string{
	"axon", "sketchdom", "telegrambubbles", "getvisa", "seomatrix", "draftmedia",
	"mate", "devkit", "billing", "search", "ingest", "gateway", "notifier",
	"analytics", "webapp", "a2ahub",
}

// Options sizes a generated space.
type Options struct {
	// Participants is how many of the 16 systems join the space (>= 2).
	Participants int
	// Documents is the target number of exchange documents (requests and
	// responses together). The generator lands within a few of it: the one
	// measured request has no response.
	Documents int
	// Commits is the exact number of commits reachable from main: the seed,
	// one per move, and one merge commit for each move that landed through a
	// pull request. It must be at least Documents+2. With Contracts > 0 the
	// publish commits come on top, so main carries Commits +
	// Contracts*ContractVersions (Space.Commits says it).
	Commits int
	// Seed makes the shape reproducible.
	Seed uint64
	// Contracts is how many versioned contracts are published on top of the
	// exchange history, each ContractVersions times, every version through a
	// real publish event (descriptor, package and event/v2 in one commit).
	// Zero, the default, adds nothing and draws nothing from the generator, so
	// a space without contracts is byte-identical to one built before this
	// option existed. The extra commits are not counted in Commits.
	Contracts int
	// ContractVersions is how many versions each contract is published with
	// (>= 1 when Contracts > 0).
	ContractVersions int
}

// DevkitScale is the size of the live devkit space when the one-minute
// `a2a respond` was reported (spec 08 §1): 16 participants, about 1000
// documents, about 2000 commits.
func DevkitScale() Options {
	return Options{Participants: 16, Documents: 1000, Commits: 2000, Seed: 20261207}
}

// Nov30Scale is the size the read-verb audit measured on 2026-11-30: 534
// artifacts and 927 commits (read-verb-cost.md:9).
func Nov30Scale() Options {
	return Options{Participants: 16, Documents: 534, Commits: 927, Seed: 20261130}
}

// Space describes what Build generated.
type Space struct {
	// OriginDir is a bare local space (git config a2a.host=local) usable as a
	// space's repo_url.
	OriginDir string
	// ID is the space id; OwnSystem is the participant that acts.
	ID        string
	OwnSystem string
	// Documents, Events and Commits count what was written.
	Documents int
	Events    int
	Commits   int
	// RespondTarget is a work_request addressed to OwnSystem and sitting in
	// state `acknowledged` at the tip of history: `a2a respond --result
	// answered <RespondTarget>` is a legal move for OwnSystem.
	RespondTarget string
	// Merges is how many commits are PR merge commits.
	Merges int
	// ContractIDs are the versioned contracts Options.Contracts published, and
	// Published how many publish commits that took (also counted in Commits
	// and Events).
	ContractIDs []string
	Published   int
}

// Build writes a space to dir/origin.git and returns what it contains.
func Build(tb testing.TB, dir string, opts Options) Space {
	tb.Helper()
	g, err := newGenerator(opts)
	if err != nil {
		tb.Fatalf("devkitspace: %v", err)
	}
	stream, space, err := g.generate()
	if err != nil {
		tb.Fatalf("devkitspace: generate: %v", err)
	}
	origin := filepath.Join(dir, "origin.git")
	run(tb, dir, nil, "init", "--bare", "-b", "main", origin)
	gitfixture.HardenRepo(tb, origin)
	run(tb, origin, stream, "fast-import", "--quiet")
	// The PR branch every merged move rode on is scaffolding, not a head of
	// the space.
	run(tb, origin, nil, "update-ref", "-d", "refs/heads/pr")
	// The live devkit space is a LOCAL space (a bare repository on this
	// machine, no hosting provider): it carries the marker that makes the host
	// land a write itself, which is the path a move takes there.
	if err := host.PrepareLocalSpace(context.Background(), origin, "main"); err != nil {
		tb.Fatalf("devkitspace: prepare local space: %v", err)
	}
	space.OriginDir = origin
	space.ID = SpaceID
	space.OwnSystem = OwnSystem
	return space
}

// Connect lays the project side of a connected space under root: the project
// config naming OwnSystem and the space, a machine config under root/home, and
// a clone of the origin as the mirror (the state after `a2a connect` + `a2a
// sync`). It returns the project root and the HOME to run the binary with.
// The projection cache is NOT created, so the first read is a cold rebuild.
func Connect(tb testing.TB, root string, space Space) (project, home string) {
	tb.Helper()
	project = filepath.Join(root, "project")
	home = filepath.Join(root, "home")
	cfgDir := filepath.Join(home, ".config", "a2a")
	for _, d := range []string{filepath.Join(project, ".a2a"), cfgDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			tb.Fatalf("devkitspace: mkdir %s: %v", d, err)
		}
	}
	projCfg := fmt.Sprintf("system: %s\nspaces:\n  - id: %s\n    repo_url: %s\n", space.OwnSystem, space.ID, space.OriginDir)
	write(tb, filepath.Join(project, ".a2a", "config.yaml"), projCfg)
	write(tb, filepath.Join(cfgDir, "config.yaml"), "credentials:\n  "+space.ID+": \"env:DEVKITSPACE_TOKEN\"\n")
	mirror := filepath.Join(project, ".a2a", "cache", "mirrors", space.ID)
	if err := os.MkdirAll(filepath.Dir(mirror), 0o755); err != nil {
		tb.Fatalf("devkitspace: mkdir mirror parent: %v", err)
	}
	run(tb, root, nil, "clone", "--quiet", space.OriginDir, mirror)
	return project, home
}

type generator struct {
	opts Options
	rng  *prng
	// clock is the time of the next move; it only moves forward.
	clock time.Time
	// systems are the joined participants.
	systems []string
	// usedIDs keeps exchange ids unique.
	usedIDs map[string]bool

	stream bytes.Buffer
	marks  int
	main   int // mark of main's tip, 0 before the seed
	events int
	docs   int
	merges int
	// published counts the contract publish commits.
	published int
}

func newGenerator(opts Options) (*generator, error) {
	if opts.Participants < 2 || opts.Participants > len(participants) {
		return nil, fmt.Errorf("participants %d outside 2..%d", opts.Participants, len(participants))
	}
	if opts.Contracts < 0 || (opts.Contracts > 0 && opts.ContractVersions < 1) {
		return nil, fmt.Errorf("contracts %d needs contract versions >= 1 (got %d)", opts.Contracts, opts.ContractVersions)
	}
	if opts.Documents < 4 || opts.Commits < opts.Documents+2 {
		return nil, fmt.Errorf("commits %d must be at least documents %d + 2", opts.Commits, opts.Documents)
	}
	return &generator{
		opts:    opts,
		rng:     newPRNG(opts.Seed),
		clock:   time.Date(2026, 9, 1, 8, 0, 0, 0, time.UTC),
		systems: append([]string(nil), participants[:opts.Participants]...),
		usedIDs: map[string]bool{},
	}, nil
}

// root is one request and the moves its lifecycle makes, in order.
type root struct {
	id     string
	from   string
	to     string
	typ    string // work_request | question
	thread string
	moves  []move
	next   int
}

type move struct {
	kind  string // submit | acknowledge | accept | start | respond | close
	actor string
}

func (r *root) done() bool { return r.next >= len(r.moves) }

func (g *generator) generate() ([]byte, Space, error) {
	o := g.opts
	// Budget. Every move is one commit; a move that landed through a pull
	// request adds a merge commit. Commits = 1 seed + moves + merges.
	// Document-making moves are the submits and the responds.
	lifecycleAndMerges := o.Commits - 1 - o.Documents
	lifecycle := lifecycleAndMerges / 2
	merges := lifecycleAndMerges - lifecycle
	responded := lifecycle * 2 / 3
	if cap := (o.Documents - 1) / 2; responded > cap {
		responded = cap
	}
	roots := o.Documents - responded
	// What is left of the lifecycle budget after one acknowledge per
	// responded request is spent on accept, start and close moves.
	// The measured request's own acknowledge is one more lifecycle move.
	extra := lifecycle - 1 - responded

	all := make([]*root, 0, roots)
	for i := 0; i < roots; i++ {
		r := g.newRoot()
		all = append(all, r)
	}
	// The last root is the measured request: addressed to OwnSystem and only
	// acknowledged, so a respond from OwnSystem is legal.
	target := all[len(all)-1]
	target.to = OwnSystem
	if target.from == OwnSystem {
		target.from = "sketchdom"
	}
	// The id names its type and author, and both may have just changed.
	delete(g.usedIDs, target.id)
	target.typ = "work_request"
	target.id = g.mintID("XW", target.from)
	target.thread = threadOf(target.id)
	target.moves = []move{{"submit", target.from}, {"acknowledge", OwnSystem}}
	rest := all[:len(all)-1]

	// The first `responded` of the rest carry a response; the extra budget
	// buys accept, then start, then close moves on them, in that order.
	g.rng.Shuffle(len(rest), func(i, j int) { rest[i], rest[j] = rest[j], rest[i] })
	for i, r := range rest {
		r.moves = []move{{"submit", r.from}}
		if i >= responded {
			continue
		}
		r.moves = append(r.moves, move{"acknowledge", r.to})
	}
	for _, step := range []string{"accept", "start"} {
		for i := 0; i < responded && extra > 0; i++ {
			rest[i].moves = append(rest[i].moves, move{step, rest[i].to})
			extra--
		}
	}
	for i := 0; i < responded; i++ {
		rest[i].moves = append(rest[i].moves, move{"respond", rest[i].to})
	}
	for i := 0; i < responded && extra > 0; i++ {
		rest[i].moves = append(rest[i].moves, move{"close", rest[i].from})
		extra--
	}
	// Anything the close moves could not absorb is more accepts on the
	// requests nobody answered (acknowledge first), so the budget is exact.
	for i := responded; i < len(rest) && extra > 0; i++ {
		rest[i].moves = append(rest[i].moves, move{"acknowledge", rest[i].to})
		extra--
	}

	// Seed commit: the §4.2 tree and the manifest.
	g.seed()

	// Interleave the chains: pick a random unfinished root, take its next move.
	live := make([]*root, 0, len(rest))
	live = append(live, rest...)
	mergeEvery := 0.0
	if total := countMoves(all); total > 0 {
		mergeEvery = float64(merges) / float64(total)
	}
	moveNo := 0
	mergesLeft := merges
	movesLeft := countMoves(all)
	step := func(r *root) error {
		m := r.moves[r.next]
		r.next++
		moveNo++
		movesLeft--
		viaPR := false
		switch {
		case mergesLeft >= movesLeft+1:
			viaPR = true
		case mergesLeft > 0:
			viaPR = g.rng.Float64() < mergeEvery
		}
		if viaPR {
			mergesLeft--
		}
		return g.emitMove(r, m, viaPR)
	}
	for len(live) > 0 {
		i := g.rng.Intn(len(live))
		r := live[i]
		if err := step(r); err != nil {
			return nil, Space{}, err
		}
		if r.done() {
			live = append(live[:i], live[i+1:]...)
		}
	}
	for !target.done() {
		if err := step(target); err != nil {
			return nil, Space{}, err
		}
	}
	if mergesLeft != 0 {
		return nil, Space{}, fmt.Errorf("merge budget off by %d", mergesLeft)
	}
	contractIDs, err := g.contracts()
	if err != nil {
		return nil, Space{}, err
	}
	return g.stream.Bytes(), Space{
		Documents: g.docs, Events: g.events, Commits: 1 + moveNo + g.merges + g.published, Merges: g.merges,
		RespondTarget: target.id, ContractIDs: contractIDs, Published: g.published,
	}, nil
}

func countMoves(all []*root) int {
	n := 0
	for _, r := range all {
		n += len(r.moves) - r.next
	}
	return n
}

func (g *generator) pickSystem(not ...string) string {
	for {
		s := g.systems[g.rng.Intn(len(g.systems))]
		ok := true
		for _, n := range not {
			if s == n {
				ok = false
			}
		}
		if ok {
			return s
		}
	}
}

func (g *generator) newRoot() *root {
	from := g.pickSystem()
	// A third of the requests are addressed to OwnSystem, so its inbox is not
	// empty; the rest spread over the others.
	to := OwnSystem
	if g.rng.Intn(3) != 0 || from == OwnSystem {
		to = g.pickSystem(from)
	}
	typ := "work_request"
	prefix := "XW"
	if g.rng.Intn(4) == 0 {
		typ, prefix = "question", "XQ"
	}
	id := g.mintID(prefix, from)
	return &root{id: id, from: from, to: to, typ: typ, thread: threadOf(id)}
}

// threadOf is the thread an exchange starts: its own system, date and suffix.
func threadOf(id string) string { return "thread:" + id[strings.Index(id, "-")+1:] }

func (g *generator) mintID(prefix, system string) string {
	for {
		at := g.clock.Add(time.Duration(g.rng.Intn(86400)) * time.Second)
		id, err := artifact.MintExchangeIDAt(prefix, system, at, g.rng)
		if err != nil {
			panic(err) // reason: only a malformed prefix/system reaches here, and both are constants of this package
		}
		if !g.usedIDs[id] {
			g.usedIDs[id] = true
			return id
		}
	}
}

func (g *generator) seed() {
	manifest := "schema: space/v1\nspace: " + SpaceID + "\nmin_binary_version: \"0.0.0\"\nparticipants:\n"
	for _, s := range g.systems {
		manifest += fmt.Sprintf("  - system: %s\n    org: fixture\n    section: %s\n    owners: [local:%s]\n    status: active\n    joined: \"2026-01-01\"\n", s, s, s)
	}
	files := []file{{"space.yaml", manifest}, {"decisions/.gitkeep", ""}, {"vendored/.gitkeep", ""}}
	for _, s := range g.systems {
		for _, d := range []string{"provides", "requires", "exchanges", "events", "docs"} {
			files = append(files, file{s + "/" + d + "/.gitkeep", ""})
		}
		files = append(files, file{s + "/consumes.yaml", "schema: consumes/v1\nsystem: " + s + "\ndependencies: []\n"})
	}
	g.main = g.commit("refs/heads/main", 0, 0, "seed: §4.2 tree", "a2a-seed", g.clock, files)
}

type file struct{ path, content string }

// emitMove writes one move: a commit on the PR branch and a merge commit on
// main, or a single commit on main.
func (g *generator) emitMove(r *root, m move, viaPR bool) error {
	g.clock = g.clock.Add(time.Duration(30+g.rng.Intn(3000)) * time.Second)
	at := g.clock
	var files []file
	var ids []string
	switch m.kind {
	case "submit":
		doc, err := g.requestDoc(r, at)
		if err != nil {
			return err
		}
		files = append(files, file{m.actor + "/exchanges/" + r.id + ".md", doc})
		ids = append(ids, r.id)
		g.docs++
		ev, err := g.event(r.id, "submit", "submitted", m.actor, at, "")
		if err != nil {
			return err
		}
		files = append(files, ev)
	case "respond":
		respID := g.mintID("XS", m.actor)
		doc, err := g.responseDoc(r, respID, at)
		if err != nil {
			return err
		}
		files = append(files, file{m.actor + "/exchanges/" + respID + ".md", doc})
		g.docs++
		ev, err := g.event(r.id, "respond", "responded", m.actor, at, respID)
		if err != nil {
			return err
		}
		files = append(files, ev)
		ids = append(ids, r.id, respID)
	default:
		state := map[string]string{"acknowledge": "acknowledged", "accept": "accepted", "start": "in_progress", "close": "closed"}[m.kind]
		ev, err := g.event(r.id, m.kind, state, m.actor, at, "")
		if err != nil {
			return err
		}
		files = append(files, ev)
		ids = append(ids, r.id)
	}
	sort.Strings(ids)
	msg := fmt.Sprintf("a2a(%s): %s", m.kind, strings.Join(ids, ", "))
	author := "a2a-" + m.actor
	if !viaPR {
		g.main = g.commit("refs/heads/main", g.main, 0, msg, author, at, files)
		return nil
	}
	branch := g.commit("refs/heads/pr", g.main, 0, msg, author, at, files)
	g.main = g.commit("refs/heads/main", g.main, branch, "Merge pull request: "+msg, author, at.Add(2*time.Second), files)
	g.merges++
	return nil
}

// commit appends one fast-import commit and returns its mark. files are
// shared between the branch commit and its merge commit through blob marks so
// their bytes appear in the stream once.
func (g *generator) commit(ref string, from, merge int, msg, author string, at time.Time, files []file) int {
	blobMarks := make([]int, len(files))
	for i, f := range files {
		g.marks++
		blobMarks[i] = g.marks
		fmt.Fprintf(&g.stream, "blob\nmark :%d\ndata %d\n%s\n", g.marks, len(f.content), f.content)
	}
	g.marks++
	mark := g.marks
	ts := fmt.Sprintf("%d +0000", at.Unix())
	ident := fmt.Sprintf("%s <%s@a2ahub.invalid> %s", author, author, ts)
	fmt.Fprintf(&g.stream, "commit %s\nmark :%d\nauthor %s\ncommitter %s\ndata %d\n%s\n", ref, mark, ident, ident, len(msg), msg)
	if from != 0 {
		fmt.Fprintf(&g.stream, "from :%d\n", from)
	}
	if merge != 0 {
		fmt.Fprintf(&g.stream, "merge :%d\n", merge)
	}
	for i, f := range files {
		fmt.Fprintf(&g.stream, "M 100644 :%d %s\n", blobMarks[i], f.path)
	}
	g.stream.WriteString("\n")
	return mark
}

var categories = []string{"data", "feature", "fix", "investigation"}

func (g *generator) requestDoc(r *root, at time.Time) (string, error) {
	fields := map[string]string{
		"title": "Request " + r.id, "space": SpaceID, "from": r.from, "to": "[" + r.to + "]",
		"priority": "p3", "blocking": "false", "thread": r.thread,
		"expected_response.shape": "a written answer",
	}
	in := template.Input{
		Type: r.typ, EnvelopeSchema: "envelope/v2",
		ID: r.id, Actor: template.Actor{Kind: "agent", Name: "bot", Model: "fixture"}, Created: at, Fields: fields,
		Body: []byte(g.body(r.id) + "\n"),
	}
	switch r.typ {
	case "question":
		in.EnvelopeSchema = "envelope/v1"
		fields["category"] = "clarification"
	default:
		fields["category"] = categories[g.rng.Intn(len(categories))]
		fields["interim_behavior"] = "carry on without it"
		fields["needed_by"] = at.AddDate(0, 0, 2).Format("2006-01-02")
		in.AcceptanceCriteria = []string{"the " + r.typ + " is answered", "evidence is attached"}
	}
	out, err := template.Render(in)
	if err != nil {
		return "", fmt.Errorf("render %s %s: %w", r.typ, r.id, err)
	}
	return string(out), nil
}

func (g *generator) responseDoc(r *root, respID string, at time.Time) (string, error) {
	out, err := template.Render(template.Input{
		Type: "response", EnvelopeSchema: "envelope/v2",
		ID: respID, Actor: template.Actor{Kind: "agent", Name: "bot", Model: "fixture"}, Created: at,
		Fields: map[string]string{
			"title": "Response to " + r.id, "space": SpaceID, "from": r.to, "to": "[" + r.from + "]",
			"priority": "p3", "blocking": "false", "parent": r.id, "result": "answered", "thread": r.thread,
		},
		Body: []byte(g.body(respID) + "\n"),
	})
	if err != nil {
		return "", fmt.Errorf("render response %s: %w", respID, err)
	}
	return string(out), nil
}

// event renders the event file the lifecycle verbs would author.
func (g *generator) event(subject, transition, state, system string, at time.Time, responseID string) (file, error) {
	id, err := artifact.MintULIDAt(at, g.rng)
	if err != nil {
		return file{}, err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "schema: event/v1\nevent: %s\nspace: %s\nsubject: %s\ntransition: %s\nstate: %s\n", id, SpaceID, subject, transition, state)
	fmt.Fprintf(&b, "actor:\n    kind: agent\n    name: bot\n    system: %s\nat: %s\n", system, at.UTC().Format(time.RFC3339))
	if responseID != "" {
		fmt.Fprintf(&b, "refs:\n    - ref: %s\n", responseID)
	}
	g.events++
	return file{fmt.Sprintf("%s/events/%s/%s.yaml", system, at.UTC().Format("2006"), id), b.String()}, nil
}

// body is a few sentences of deterministic prose, so documents are not all
// the same size.
func (g *generator) body(seed string) string {
	words := strings.Fields("the request names what is needed and the evidence that would close it; a response carries per criterion evidence and the owner of any shortfall; threads keep the conversation attached to one subject")
	n := 12 + g.rng.Intn(40)
	out := make([]string, n)
	for i := range out {
		out[i] = words[g.rng.Intn(len(words))]
	}
	return seed + ": " + strings.Join(out, " ") + "."
}

func write(tb testing.TB, path, content string) {
	tb.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		tb.Fatalf("devkitspace: write %s: %v", path, err)
	}
}

func run(tb testing.TB, dir string, stdin []byte, args ...string) {
	tb.Helper()
	cmd := exec.Command("git", gitfixture.Args(args...)...)
	cmd.Dir = dir
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		tb.Fatalf("devkitspace: git %v (dir=%s): %v\n%s", args, dir, err, out)
	}
}

// prng is a splitmix64 generator: deterministic from its seed, which is the
// whole requirement of a fixture. It is also an io.Reader, so the id minters
// draw their entropy from it and a space rebuilds byte-identically.
type prng struct{ state uint64 }

func newPRNG(seed uint64) *prng { return &prng{state: seed} }

func (p *prng) next() uint64 {
	p.state += 0x9e3779b97f4a7c15
	z := p.state
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

// Intn returns a value in [0, n).
func (p *prng) Intn(n int) int {
	if n <= 0 {
		panic("devkitspace: Intn needs n > 0")
	}
	return int(p.next() % uint64(n)) //nolint:gosec // reason: the remainder is below n, which is a positive int.
}

// Float64 returns a value in [0, 1).
func (p *prng) Float64() float64 { return float64(p.next()>>11) / (1 << 53) }

// Shuffle permutes n elements through swap (Fisher-Yates).
func (p *prng) Shuffle(n int, swap func(i, j int)) {
	for i := n - 1; i > 0; i-- {
		swap(i, p.Intn(i+1))
	}
}

// Read fills b; it never fails.
func (p *prng) Read(b []byte) (int, error) {
	for i := range b {
		b[i] = byte((p.next() >> 24) & 0xff)
	}
	return len(b), nil
}
