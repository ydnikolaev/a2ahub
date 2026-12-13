package cache

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ydnikolaev/a2ahub/internal/artifact"
	"github.com/ydnikolaev/a2ahub/internal/avatar"
	"github.com/ydnikolaev/a2ahub/internal/datapackage"
	"github.com/ydnikolaev/a2ahub/internal/fold"
	"github.com/ydnikolaev/a2ahub/internal/host"
	"github.com/ydnikolaev/a2ahub/internal/pendency"
	"github.com/ydnikolaev/a2ahub/internal/release"
	"github.com/ydnikolaev/a2ahub/internal/space"
	"github.com/ydnikolaev/a2ahub/internal/version"
	"gopkg.in/yaml.v3"
)

// SpaceMirror is one connected space's local read surface: its mirror
// clone's working directory (already cloned/fetched via
// space.CloneOrFetch) and its structurally-parsed manifest. cmd/a2a
// (lead, post-wave) builds one of these per space.ProjectConfig.Spaces
// entry.
type SpaceMirror struct {
	SpaceID string
	Dir     string
	RepoURL string
	// Credential authenticates THIS space's mirror refresh. It is per-space
	// because credentials are per-space (A2A_TOKEN_<SPACE_ID>, or this
	// machine's config reference for the id), and the read path had no way to
	// carry one until a private space made that fatal. Empty means "refresh
	// tokenless", which every public space needs and gets.
	//
	// It is a resolved secret, so it inherits host.Credential's rules: never
	// logged, never persisted, never placed in anything that serializes —
	// which is why SpaceMirror itself carries no struct tags.
	//
	// Static carrier only: production leaves it empty and installs a resolver
	// on the Store (SetCredentialResolver), so a verb that never fetches never
	// resolves a credential (and never starts the `gh` process resolving one
	// can cost).
	Credential host.Credential
	Manifest   space.Manifest
}

// Store is this package's facade: every P7 read verb (inbox/outbox/
// show/thread/search/contracts/statusline) is a thin call into one of
// its methods. It composes internal/fold over every connected space's
// mirror — once per Store per mirror HEAD. The only in-memory state is the
// per-Store index memo (index, below), keyed by each mirror's HEAD commit and
// dropped by every fetch this Store performs; beneath it, a build first asks
// the disk projection (projection.go) whether an earlier process already built
// this exact mirror state. Both are pure functions of the mirror, so losing
// either costs one rebuild, never data (D-001: nothing this package cannot
// rebuild from git + the on-disk cursor/marker/projection files is kept
// anywhere, and none of it is authoritative).
type Store struct {
	ownSystem string
	cacheDir  string
	spacesMu  sync.RWMutex
	spaces    []SpaceMirror
	now       Clock
	ttl       time.Duration

	// cloneOrFetch is refresh.go's injected mirror-refresh primitive
	// (SyncIfStale's own read of it — the M1 stale-read fix, AC-1050).
	// NewStore defaults it to space.CloneOrFetch; SetCloneOrFetchForTest
	// overrides it (same test-only DI convention as
	// feedback.Submitter.SetCloneOrFetchForTest /
	// cli.SyncCommand's own cloneOrFetch field).
	cloneOrFetch func(ctx context.Context, dir, repoURL string, credential host.Credential) error

	// syncTotalBudget and syncPerMirrorTimeout are refresh.go's two wall-clock
	// bounds. NewStore leaves them zero and refresh.go reads them through
	// accessors that fall back to the package constants, so production
	// behaviour is byte-identical and every existing caller is untouched.
	//
	// They exist because the tests that prove the BUDGET RULE had to spend the
	// budget to prove it. TestSyncIfStale_BudgetExhaustion_NamesUnattemptedMirrors
	// asserts a scheduling fact — the third mirror is never attempted and is
	// named with ErrSyncBudgetExhausted — and burned 13s of real wall clock
	// reaching it, because 10s+5s were compiled in. The assertion is about the
	// rule, not about the number; injecting the number keeps the rule and
	// stops paying for it.
	syncTotalBudget      time.Duration
	syncPerMirrorTimeout time.Duration

	// update.go's T3/T4 fields — all zero-value until EnableUpdateNotice
	// is called (never by NewStore itself, so every existing caller's
	// Statusline output stays byte-unchanged until the lead wires the
	// setter at a call site).
	updateEnabled       bool
	updateBinaryVersion string
	updateCachePath     string
	updateDetailPath    string
	updateRepo          string
	// updateBuild carries the channel (D-040) the notice is judged for: a local
	// build is never told to update. Zero value = a release build.
	updateBuild   version.Build
	updateTTL     time.Duration
	updateChecker func(context.Context)

	// resolvePendency is the one relation evaluator injected only so the
	// dashboard resistance test can count evaluations. NewStore always wires
	// the canonical resolveVerdict; production callers have no setter.
	resolvePendency func(foldedArtifact, string, space.Manifest, string) pendency.Verdict

	// credentialResolver supplies a space's mirror-refresh credential at the
	// moment a fetch actually runs (credentialFor). It is DI from cmd/a2a
	// (SetCredentialResolver); nil means "tokenless". credCache holds each
	// space's answer so a wait loop that fetches repeatedly resolves once,
	// as the eager read-side resolution it replaces did.
	credentialResolver func(ctx context.Context, spaceID string) host.Credential
	credMu             sync.Mutex
	credCache          map[string]host.Credential

	// indexMu guards indexMemo and serializes index builds. indexBuilder is
	// buildIndex's injected seam (nil means buildIndex itself); a test counts
	// builds through it.
	indexMu      sync.Mutex
	indexMemo    map[string]indexMemoEntry
	indexBuilder func(ctx context.Context, spaceID, dir, ownSystem string, manifest space.Manifest) ([]foldedArtifact, []SkippedFile, error)

	// proj is the disk half of the read model (projection.go): every build this
	// Store performs goes through it, beneath the in-process memo. Always set by
	// NewStore; it disables itself when cacheDir is empty.
	proj *projector

	// lastSyncNanos is how long this Store's last SyncIfStale pass took, in
	// nanoseconds (0 when nothing was stale or it never ran). The mirror
	// refresh runs in the caller BEFORE the read verb does, so a verb that
	// reports its own phases (`a2a inbox --timing`) reads it back from here.
	lastSyncNanos atomic.Int64
}

// indexMemoEntry is one mirror's built read model, valid while the mirror's
// HEAD is head. artifacts is the memo's own copy, never handed out: index
// returns clones, because applyExpiredOverlay stamps a time-dependent field.
type indexMemoEntry struct {
	dir       string
	head      string
	artifacts []foldedArtifact
	skips     []SkippedFile
}

// NewStore constructs a Store. ownSystem is this project's configured
// own system id (§7.4); cacheDir is `.a2a/cache/`'s path (cursor +
// pending-marker files live under it — never spaces' mirror working
// trees, which cacheDir's own "mirrors/" sibling subdir already owns per
// space.ResolveMirrorLocation's default). now must not be nil (rails
// anti-pattern #10). ttl is the statusline refresh TTL (§7.5); zero
// defaults to DefaultStatuslineTTL.
func NewStore(ownSystem, cacheDir string, spaces []SpaceMirror, now Clock, ttl time.Duration) *Store {
	if ttl <= 0 {
		ttl = DefaultStatuslineTTL
	}
	return &Store{
		ownSystem: ownSystem, cacheDir: cacheDir, spaces: spaces, now: now, ttl: ttl,
		cloneOrFetch: space.CloneOrFetch, resolvePendency: resolveVerdict,
		proj: newProjector(cacheDir),
	}
}

// projectedIndex is this Store's one way to obtain a space's read model: the
// stored projection when the mirror, own system, manifest and binary are the
// ones it was built for, otherwise a build (which then refreshes it). head is
// the mirror HEAD when the caller has it ("" resolves it here).
func (s *Store) projectedIndex(ctx context.Context, spaceID, dir, head string, manifest space.Manifest) ([]foldedArtifact, []SkippedFile, error) {
	return projectedIndex(ctx, s.proj, spaceID, dir, head, s.ownSystem, manifest)
}

// SetCloneOrFetchForTest overrides the injected mirror-refresh seam
// (test-only DI, rails anti-pattern #10 convention — same shape as
// feedback.Submitter.SetCloneOrFetchForTest). Production always uses
// NewStore's own space.CloneOrFetch default; refresh_test.go uses this to
// inject a call-counting / failing fake without a real network fetch.
func (s *Store) SetCloneOrFetchForTest(f func(ctx context.Context, dir, repoURL string, credential host.Credential) error) {
	s.cloneOrFetch = f
}

// SetCredentialResolver installs the lazy read-side credential source: resolve
// is called with a space id only when this Store is about to fetch that
// space's mirror (a fetch also never asks twice for one space). The returned
// credential is a resolved secret and is handled as SpaceMirror.Credential's
// doc says: never logged, never persisted. DI at cmd/a2a only.
func (s *Store) SetCredentialResolver(resolve func(ctx context.Context, spaceID string) host.Credential) {
	s.credMu.Lock()
	defer s.credMu.Unlock()
	s.credentialResolver = resolve
	s.credCache = nil
}

// credentialFor is the one place a mirror fetch obtains its credential: a
// credential carried statically on the SpaceMirror wins, otherwise the
// resolver is asked (once per space). A verb that never fetches never gets
// here.
func (s *Store) credentialFor(ctx context.Context, sm SpaceMirror) host.Credential {
	if sm.Credential.Token != "" {
		return sm.Credential
	}
	s.credMu.Lock()
	defer s.credMu.Unlock()
	if s.credentialResolver == nil {
		return host.Credential{}
	}
	if c, ok := s.credCache[sm.SpaceID]; ok {
		return c
	}
	c := s.credentialResolver(ctx, sm.SpaceID)
	if ctx.Err() == nil { // a cancelled resolution says nothing about the credential
		if s.credCache == nil {
			s.credCache = map[string]host.Credential{}
		}
		s.credCache[sm.SpaceID] = c
	}
	return c
}

// fetchMirror is the one place this Store refreshes a mirror: it resolves the
// credential lazily, runs the injected clone/fetch, and drops the index memo
// whatever the outcome (a failed fetch can still have moved refs).
func (s *Store) fetchMirror(ctx context.Context, sm SpaceMirror) error {
	err := s.cloneOrFetch(ctx, sm.Dir, sm.RepoURL, s.credentialFor(ctx, sm))
	s.invalidateIndex()
	return err
}

func (s *Store) cursorPath() string { return filepath.Join(s.cacheDir, "cursor.json") }

// OwnSystem returns this project's configured own system id (the dashboard's
// ego node / --system default).
func (s *Store) OwnSystem() string { return s.ownSystem }

// SpaceMirrors returns a read-only view of the connected space mirrors (id,
// dir, repo URL, manifest) — the dashboard reads nodes (participants), the
// connected-repo list, and each mirror's dir (to walk consumes.yaml) from here
// rather than replicating wire.go's buildStore wiring. The returned slice is a
// stable snapshot; callers must not mutate manifests' nested values.
func (s *Store) SpaceMirrors() []SpaceMirror { return s.spaceMirrorsSnapshot() }

// spaceMirrorsSnapshot returns a stable copy of the connected-space slice.
// SyncIfStale replaces a mirror's Manifest after fetching; readers must not
// retain or range over s.spaces while that replacement is in progress.
// Manifest's nested slices are safe to share because Store never mutates a
// published manifest in place: refresh installs a newly parsed value.
func (s *Store) spaceMirrorsSnapshot() []SpaceMirror {
	s.spacesMu.RLock()
	defer s.spacesMu.RUnlock()
	return append([]SpaceMirror(nil), s.spaces...)
}

// ClassificationSummaries walks the same decoded artifact corpus as the read
// index and returns policy-free facts for each connected space. It deliberately
// does not call doctor or infer repository visibility.
func (s *Store) ClassificationSummaries(ctx context.Context) ([]ClassificationSummary, error) {
	spaces := s.spaceMirrorsSnapshot()
	out := make([]ClassificationSummary, 0, len(spaces))
	for _, sm := range spaces {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		artifacts, skipped, err := walkArtifacts(sm.Dir)
		if err != nil {
			return nil, fmt.Errorf("cache: classification summary %s: %w", sm.SpaceID, err)
		}
		summary := ClassificationSummary{
			Space: sm.SpaceID, DecodedCount: len(artifacts), SkippedCount: len(skipped),
			Complete: len(skipped) == 0, Skipped: append([]SkippedFile(nil), skipped...),
		}
		highestRank := 0
		for _, artifact := range artifacts {
			classification := artifact.Env.Classification
			if classification == "" {
				classification = "internal"
			}
			rank, known := classificationRank(classification)
			if !known {
				summary.Complete = false
				summary.IncompletePaths = append(summary.IncompletePaths, artifact.RelPath)
				continue
			}
			if summary.Highest == "" || rank > highestRank {
				summary.Highest, highestRank = classification, rank
			}
		}
		summary.IncompleteCount = len(summary.IncompletePaths)
		sort.Strings(summary.IncompletePaths)
		out = append(out, summary)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Space < out[j].Space })
	return out, nil
}

func classificationRank(classification string) (int, bool) {
	switch classification {
	case "public":
		return 0, true
	case "internal":
		return 1, true
	case "restricted":
		return 2, true
	default:
		return 0, false
	}
}

// AvatarDataURL reads one validated, project-local avatar cache record. It is
// intentionally a Store capability so HTML does not learn the cache layout;
// the false result is a normal monogram fallback, never a render failure.
func (s *Store) AvatarDataURL(login string) (string, bool) {
	return avatar.DataURL(s.cacheDir, login)
}

// SpaceSyncFacts returns one cache-owned mirror snapshot fact per connected
// space, in the same order as SpaceMirrors. It keeps exact HEAD revision,
// mirrorSyncAge and the TTL in their owner instead of making the HTML layer
// inspect .git metadata or duplicate stale policy.
func (s *Store) SpaceSyncFacts(ctx context.Context) []SpaceSyncInfo {
	spaces := s.spaceMirrorsSnapshot()
	out := make([]SpaceSyncInfo, 0, len(spaces))
	now := s.now()
	for _, sm := range spaces {
		age, synced := mirrorSyncAge(now, sm.Dir)
		revision, _ := mirrorHead(ctx, sm.Dir) // reason: an unreadable HEAD is an unknown revision, reported as empty
		out = append(out, SpaceSyncInfo{
			Space: sm.SpaceID, Revision: revision,
			Age: age, Synced: synced, Stale: !synced || age > s.ttl,
		})
	}
	return out
}

// EnableUpdateNotice turns on the T3/T4 update-notice mechanism on an
// already-constructed Store: a post-construction setter, deliberately NOT a
// NewStore parameter, so every existing call site's behavior (and
// Statusline's byte output) is unaffected until a caller opts in.
// binaryVersion is this build's bare current version (release.Resolve's
// "current"); cachePath is the T3 machine-level update-check cache file
// (release.CachePath()); ttl is the cache's freshness window (<=0 defaults
// to DefaultUpdateCheckTTL); checker is the background refresh function
// (typically release.NewChecker's return value) triggerUpdateRefreshIfStale
// spawns detached when the cache is stale — nil disables the refresh
// trigger while still allowing UpdateNotice to render from whatever the
// cache already holds. StatuslineRefreshNeeded reads checker presence and
// cache freshness, while the CLI-owned detached `a2a sync` invokes the
// canonical checker out of process.
func (s *Store) EnableUpdateNotice(binaryVersion, cachePath string, ttl time.Duration, checker func(context.Context)) {
	if ttl <= 0 {
		ttl = DefaultUpdateCheckTTL
	}
	s.updateEnabled = true
	s.updateBinaryVersion = binaryVersion
	s.updateCachePath = cachePath
	s.updateDetailPath = filepath.Join(filepath.Dir(cachePath), "release-detail.json")
	s.updateRepo = release.DefaultUpdateRepo
	s.updateTTL = ttl
	s.updateChecker = checker
}

// index composes every connected space's read-model (buildIndex) — the
// one place every verb below funnels through. The second return value is
// each space's SkippedFile report (see skipped.go) — a space-level fact,
// never merged into foldedArtifact, because a skip's whole point is that
// no per-item foldedArtifact exists for it.
//
// Each mirror is built once per HEAD commit per Store: the result is memoized
// under the mirror's mirrorHead and dropped by fetchMirror /
// refreshManifestAfterFetch, so a verb that reads the model twice (a query,
// then its skip advisory) folds the space once. A mirror whose HEAD cannot be
// read is never memoized — it is rebuilt every call, the safe direction.
//
// The memo is a pure function of the mirror (D-001), and what it hands out is
// copy-safe: the slices are fresh per call and the time-dependent overlay is
// stamped on the caller's copy with s.now() at call time, never cached.
// foldedArtifact's nested maps, slices and Raw bytes are SHARED between calls
// and are read-only by contract — every caller already derives its own values
// from them (a caller that must reorder copies first, as sortMembers does).
func (s *Store) index(ctx context.Context) (map[string][]foldedArtifact, map[string][]SkippedFile, error) {
	spaces := s.spaceMirrorsSnapshot()
	out := make(map[string][]foldedArtifact, len(spaces))
	skips := make(map[string][]SkippedFile, len(spaces))
	s.indexMu.Lock()
	defer s.indexMu.Unlock()
	for _, sm := range spaces {
		entry, err := s.indexSpace(ctx, sm)
		if err != nil {
			return nil, nil, fmt.Errorf("cache: Store.index: space %s: %w", sm.SpaceID, err)
		}
		fa := slices.Clone(entry.artifacts)
		applyExpiredOverlay(fa, s.now())
		canonicalizeAddresses(fa, sm.Manifest)
		out[sm.SpaceID] = fa
		skips[sm.SpaceID] = slices.Clone(entry.skips)
	}
	return out, skips, nil
}

// indexSpace returns sm's built model, from the memo when its mirror HEAD is
// unchanged. The caller holds indexMu.
func (s *Store) indexSpace(ctx context.Context, sm SpaceMirror) (indexMemoEntry, error) {
	head, headErr := mirrorHead(ctx, sm.Dir)
	if headErr == nil {
		if e, ok := s.indexMemo[sm.SpaceID]; ok && e.head == head && e.dir == sm.Dir {
			return e, nil
		}
	}
	var fa []foldedArtifact
	var sk []SkippedFile
	var err error
	switch {
	case s.indexBuilder != nil:
		fa, sk, err = s.indexBuilder(ctx, sm.SpaceID, sm.Dir, s.ownSystem, sm.Manifest)
	case headErr == nil:
		fa, sk, err = s.projectedIndex(ctx, sm.SpaceID, sm.Dir, head, sm.Manifest)
	default:
		fa, sk, err = buildIndex(ctx, sm.SpaceID, sm.Dir, s.ownSystem, sm.Manifest) // no HEAD: nothing to key a projection on
	}
	if err != nil {
		return indexMemoEntry{}, err
	}
	e := indexMemoEntry{dir: sm.Dir, head: head, artifacts: fa, skips: sk}
	if headErr == nil {
		if s.indexMemo == nil {
			s.indexMemo = map[string]indexMemoEntry{}
		}
		s.indexMemo[sm.SpaceID] = e
	}
	return e, nil
}

// invalidateIndex drops every memoized mirror model. Anything that can change
// a mirror's content or manifest under this Store calls it.
func (s *Store) invalidateIndex() {
	s.indexMu.Lock()
	defer s.indexMu.Unlock()
	s.indexMemo = nil
}

// mirrorHead is the mirror's working HEAD commit (`git rev-parse --verify
// HEAD`): the key the index memo is valid under, and the one lookup of it —
// every caller that needs "has this mirror moved" asks here. It is NOT
// readMirrorHead (wait.go), which reads the remote-tracking main.
func mirrorHead(ctx context.Context, dir string) (string, error) {
	out, err := runGitOutput(ctx, dir, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// canonicalizedCopy is the one home of "clone the projected artifacts, then
// canonicalise the clone's addresses": every reader of projectedIndex output
// that compares `from`/`to`/required approvers with a system id goes through it
// (Store.index, the waiter, OperationalEvidence, BuildNotifyIndex), so a renamed
// participant is the same system on every read path. The input — the memoised or
// stored projection — is never mutated; applyExpiredOverlay stays with
// Store.index, which alone stamps it.
func canonicalizedCopy(artifacts []foldedArtifact, manifest space.Manifest) []foldedArtifact {
	out := slices.Clone(artifacts)
	canonicalizeAddresses(out, manifest)
	return out
}

// canonicalizeAddresses is the query layer's half of a participant rename (spec
// 06 §11): after the projection is read, every artifact's `from`, `to` and required approvers name
// the participant that holds the id now, so "mine", "addressed to me" and every
// per-system grouping answer for the renamed system under either id. It runs on
// index's clone, over the manifest of the space the artifact was read from, and
// replaces `to` with a fresh slice rather than editing the shared one, so the
// memo and the stored projection keep the ids the documents were written with.
func canonicalizeAddresses(artifacts []foldedArtifact, manifest space.Manifest) {
	if !manifest.HasPreviousSystemIDs() {
		return
	}
	for i := range artifacts {
		env := &artifacts[i].Env
		env.From = manifest.CanonicalSystem(env.From)
		env.To = canonicalizeTo(manifest, env.To)
		if len(env.RequiredApprovers) > 0 {
			env.RequiredApprovers = manifest.CanonicalAddressees(env.RequiredApprovers)
		}
	}
}

// canonicalizeTo canonicalises the addressees of an envelope's `to`, which is
// either the scalar "all" broadcast or a list. A scalar is left exactly as
// written — the broadcast readers (envelopeProbe.isBroadcast) assert a string —
// and a list keeps the element shape it was decoded in ([]any from YAML,
// []string from a caller) so no reader sees a different type than before.
func canonicalizeTo(manifest space.Manifest, to any) any {
	switch typed := to.(type) {
	case []any:
		out := make([]any, len(typed))
		for i, element := range typed {
			if name, ok := element.(string); ok {
				out[i] = manifest.CanonicalSystem(name)
			} else {
				out[i] = element
			}
		}
		return out
	case []string:
		return manifest.CanonicalAddressees(typed)
	default:
		return to
	}
}

// applyExpiredOverlay is F5's own wiring (defects-fix-2026-08 P5,
// docs/inbox/defects/02-narrow-answers-survey.md): fold.ExpiredOverlay had
// zero production callers.
//
// Applied HERE, once per Store.index build, rather than inside buildIndex
// itself: buildIndex has callers outside this wave's allowlist
// (internal/cache/operational.go and four of this package's own _test.go
// files not granted here), so threading a `now` parameter through its own
// signature would touch every one of them for a fact only Store.index's
// own callers need — and Store.index IS the one chokepoint every read verb
// funnels through (this file's own doc comment on index, above), so this
// single call site reaches every one of them, dashboard included
// (dashboard.go's DashboardSnapshot calls s.index(ctx) at its own line 27).
//
// Gated to KindAnnouncement only: Env.ValidUntil is the shared
// base-envelope field, and a contract's own use of it (deprecation
// sunset, contract_window.go's own Sunset: fa.Env.ValidUntil) is a
// DIFFERENT domain question the operator refused to conflate with this one
// (03-domain.md:115, "never time-triggered" — F3, defects/02): applying
// the §3.4.7 expired overlay to a contract's sunset would misreport a
// retire-readiness fact the domain deliberately does not compute this way.
//
// fold.ExpiredOverlay's own doc comment names it a "display overlay" —
// never a state, never an event. It is stored on foldedArtifact.expired,
// an unexported field: the ONLY safe wiring destination this wave's
// allowlist reaches. Both internal/html's own projection gates
// (item_projection_test.go, openitem_projection_test.go — off-limits)
// assert cache.Item/OpenItem's EXPORTED field set against html.Item/
// ThreadOpenItem 1:1, so a new EXPORTED field here would fail a gate this
// wave cannot fix. Surfacing it on the wire (a reader-visible "past its
// stated validity" fact) is P8's own decision, not this wave's.
func applyExpiredOverlay(artifacts []foldedArtifact, now time.Time) {
	for i := range artifacts {
		if artifacts[i].kind() != fold.KindAnnouncement {
			continue
		}
		artifacts[i].expired = fold.ExpiredOverlay(parseTimeField(artifacts[i].Env.ValidUntil), now)
	}
}

// spaceSyncStale reports whether spaceID's mirror sync-age exceeds the
// Store's TTL (never-synced counts as stale).
func (s *Store) spaceSyncStale(spaceID string) bool {
	for _, sm := range s.spaceMirrorsSnapshot() {
		if sm.SpaceID == spaceID {
			age, synced := mirrorSyncAge(s.now(), sm.Dir)
			return !synced || age > s.ttl
		}
	}
	return true
}

func (s *Store) slaFor(spaceID string) time.Duration {
	for _, sm := range s.spaceMirrorsSnapshot() {
		if sm.SpaceID == spaceID {
			return slaFromManifest(sm.Manifest)
		}
	}
	return DefaultStalenessSLA
}

// slaFromManifest reads space.yaml's OPTIONAL `staleness_sla_days`
// extension field (OP-208: "space.yaml, default 7 days") straight from
// Manifest.Raw — the schema's own additionalProperties:true permissive
// typing (Open Q1, no normative field name exists yet for this override;
// this package's own naming choice, see v1-min spec 07 §11).
func slaFromManifest(m space.Manifest) time.Duration {
	if len(m.Raw) == 0 {
		return DefaultStalenessSLA
	}
	var probe struct {
		StalenessSLADays int `yaml:"staleness_sla_days"`
	}
	if err := yaml.Unmarshal(m.Raw, &probe); err != nil || probe.StalenessSLADays <= 0 {
		return DefaultStalenessSLA
	}
	return time.Duration(probe.StalenessSLADays) * 24 * time.Hour
}

func toItem(fa foldedArtifact, canon func(string) string, syncStale, pendingMerge bool) Item {
	sender := senderStateOf(fa, canon)
	return Item{
		Space: fa.SpaceID, ID: fa.Env.ID, Type: fa.Env.Type, Title: fa.Env.Title,
		From: fa.Env.From, To: normalizeTo(fa.Env.To), State: string(fa.Result.State),
		Priority: fa.Env.Priority, Blocking: fa.Env.Blocking, NeededBy: fa.Env.NeededBy,
		Thread: fa.Env.Thread, PendingMerge: pendingMerge, SyncStale: syncStale,
		CreatedAt: parseTimeField(fa.Env.Created), CreatedSeq: fa.Seq, CreatedOrderKnown: fa.OrderKnown,
		LatestEventAt: fa.LatestEventAt, LatestEventSeq: fa.LatestEventSeq, LatestEventID: fa.LatestEventID,
		Description: bodySummary(fa.Raw, 240),
		// OutcomeOfDocument, not the pure OutcomeOf: defects/01 (P5,
		// docs/inbox/defects/01-open-without-a-waiter.md). fa.moveOwed is
		// mirror.go's own per-document fact (foldedArtifact's own doc
		// comment), resolved once during the build pass through
		// resolveVerdict — never re-derived here. OutcomeOf stays the pure
		// fallback for every pair OutcomeOfDocument does not narrow on.
		Outcome:    fold.OutcomeOfDocument(fa.kind(), fa.Result.State, fa.moveOwed),
		Terminal:   fold.Terminal(fa.kind(), fa.Result.State),
		StateSince: fa.StateSince, StateBy: fa.StateBy, StateEvent: fa.StateEventID,
		// Sender-facing facts, from the one pure function every surface shares.
		Holder: sender.Holder, HolderSince: sender.HolderSince, AnsweredWithoutAccept: sender.AnsweredWithoutAccept,
		// OperationalItems is spec 05 AC4's per-item x_operational[]
		// projection (epic-backlog B25) — carried whole from
		// foldedArtifact.OperationalItems, itself mirror.go's
		// DeriveOperationalItems output, never re-derived here: nil for
		// every non-contract artifact, same as cache.OpenItem/
		// html.ThreadOpenItem already carry it.
		OperationalItems: fa.OperationalItems,
	}
}

// bodySummary extracts a short human-readable description from an artifact's
// body (the markdown after its frontmatter): the first non-empty paragraph,
// whitespace-collapsed, a leading markdown heading/quote marker trimmed, capped
// at max runes. Returns "" for a missing/empty body or an unparseable file
// (degrade, never fail the caller). Used for the dashboard's item + contract
// descriptions (D-001/D-002).
func bodySummary(raw []byte, max int) string {
	if max < 1 {
		max = 1
	}
	fm, err := artifact.ParseFrontmatter(raw)
	if err != nil {
		return ""
	}
	body := strings.ReplaceAll(string(fm.Body), "\r\n", "\n") // CRLF → LF so the split matches
	s := strings.TrimSpace(body)
	if s == "" {
		return ""
	}
	if i := strings.Index(s, "\n\n"); i >= 0 {
		s = s[:i] // first paragraph only
	}
	s = trimLeadingMarker(s)
	s = strings.Join(strings.Fields(s), " ") // collapse internal whitespace + newlines
	if r := []rune(s); len(r) > max {
		s = strings.TrimSpace(string(r[:max-1])) + "…"
	}
	return s
}

// trimLeadingMarker drops ONE leading markdown block marker — an ATX heading
// (`#`+), a blockquote (`>`), or a list bullet (`-`/`*`/`+`) — but only when it
// is a real marker, i.e. followed by a space. So prose like "-50°C is cold" or
// "**bold**" keeps its leading character (the old blanket TrimLeft mangled it).
func trimLeadingMarker(s string) string {
	t := strings.TrimLeft(s, " \t")
	if h := strings.TrimLeft(t, "#"); h != t && strings.HasPrefix(h, " ") {
		return strings.TrimLeft(h, " ") // heading: '#'+ then space
	}
	for _, m := range []string{"> ", "- ", "* ", "+ "} {
		if strings.HasPrefix(t, m) {
			return strings.TrimLeft(t[len(m):], " ")
		}
	}
	return s
}

func sortItems(items []Item) {
	sort.Slice(items, func(i, j int) bool {
		if items[i].Space != items[j].Space {
			return items[i].Space < items[j].Space
		}
		return items[i].ID < items[j].ID
	})
}

// Inbox computes `a2a inbox` (OP-207): actionableOnly=false is the base
// §4.2 "to includes me" query; actionableOnly=true applies the
// normative 5-condition `--actionable` union instead (a different,
// broader query — see actionableReasons' doc comment). Every call
// advances the per-system read cursor (spec 07 "what to do" #2: "inbox
// ... advances the read cursor on run" — unqualified by the flag).
func (s *Store) Inbox(ctx context.Context, actionableOnly bool) ([]Item, error) {
	return s.inbox(ctx, actionableOnly, true, false, false)
}

// InboxSnapshot computes the same read model as Inbox without advancing the
// human read cursor. Passive presentation surfaces such as local HTML use
// this method; OP-207's explicit inbox read remains the only cursor writer.
func (s *Store) InboxSnapshot(ctx context.Context, actionableOnly bool) ([]Item, error) {
	return s.inbox(ctx, actionableOnly, false, true, false)
}

// OpenInboxSnapshot returns the passive inbox projection used by surfaces
// that promise to show exchanges still in progress. The CLI's ordinary inbox
// deliberately includes every artifact addressed to this system, including
// terminal history; presentation code must not silently relabel that broader
// query as "in flight".
func (s *Store) OpenInboxSnapshot(ctx context.Context) ([]Item, error) {
	return s.inbox(ctx, false, false, true, true)
}

// ExchangeArchiveSnapshot returns every terminal artifact that belongs to the
// current system's exchange: documents it authored or documents addressed to
// it. Active Inbox/Outbox keep their operational meaning, while this explicit
// archive makes the durable Git record discoverable instead of letting a
// completed conversation appear to vanish from the dashboard.
func (s *Store) ExchangeArchiveSnapshot(ctx context.Context) ([]Item, error) {
	idx, _, err := s.index(ctx)
	if err != nil {
		return nil, err
	}
	prior, err := loadCursor(s.cursorPath())
	if err != nil {
		return nil, err
	}
	var out []Item
	for spaceID, artifacts := range idx {
		stale := s.spaceSyncStale(spaceID)
		markers, _ := ReadMarkers(s.cacheDir, spaceID)
		pending := markerSet(markers)
		manifest := s.manifestFor(spaceID)
		for _, fa := range artifacts {
			if exchangeActive(fa, s.ownSystem, manifest) {
				continue
			}
			if !ownedByMe(fa, s.ownSystem) && !addressedToMe(fa, s.ownSystem) {
				continue
			}
			item := toItem(fa, manifest.CanonicalSystem, stale, pending[fa.Env.ID])
			_, seen := prior.Items[fa.Env.ID]
			item.New = !seen
			out = append(out, item)
		}
	}
	sortItems(out)
	return out, nil
}

func (s *Store) inbox(ctx context.Context, actionableOnly, advance, annotate, exchangeActiveOnly bool) ([]Item, error) {
	phases := phasesFrom(ctx)
	idx, _, err := s.index(ctx)
	phases.Mark("index")
	if err != nil {
		return nil, err
	}
	prior, err := loadCursor(s.cursorPath())
	if err != nil {
		return nil, err
	}

	var out []Item
	for spaceID, artifacts := range idx {
		manifest := s.manifestFor(spaceID)
		stale := s.spaceSyncStale(spaceID)
		markers, _ := ReadMarkers(s.cacheDir, spaceID)
		pending := markerSet(markers)
		// byID is keyed on the whole space so responseParentFrom can
		// distinguish a missing parent from one that exists in a different
		// thread. Only a same-thread parent is resolvable; both anomalous
		// shapes take the thread surface's response-author fallback.
		byID := byArtifactID(artifacts)
		var yourMove map[string]bool
		if annotate {
			yourMove = yourMoveByArtifact(artifacts, s.manifestFor(spaceID), s.ownSystem)
		}
		for _, fa := range artifacts {
			if exchangeActiveOnly && !exchangeActive(fa, s.ownSystem, manifest) {
				continue
			}
			// The verdict is computed for EVERY item now, not only when a
			// caller asked to filter or annotate. It is a pure table lookup
			// over facts already in hand, and it is the one answer all four
			// surfaces have to agree on — computing it conditionally is how
			// `a2a inbox --json` came to omit fields the dashboard showed
			// for the same artifact.
			//
			// parentFrom resolves a response artifact's parent against this
			// space's own byID index (responseParentFrom, inbox.go) —
			// mirroring threadview.go's buildOpenItems so a response's
			// pendency verdict no longer differs between `a2a thread` and
			// `a2a inbox` for the same artifact.
			parentFrom := responseParentFrom(fa, byID)
			reasons, verdict := actionableReasonsForResponse(fa, s.ownSystem, manifest, parentFrom)
			switch {
			case actionableOnly:
				if len(reasons) == 0 {
					continue
				}
			case !addressedToMe(fa, s.ownSystem):
				continue
			case !annotate:
				// Reasons are an --actionable/annotate concern; the verdict
				// itself stays, because every surface needs it.
				reasons = nil
			}
			item := toItem(fa, manifest.CanonicalSystem, stale, pending[fa.Env.ID])
			item.WaitingOn = verdict.Owners
			item.ExpectedTransition = verdict.Expected
			item.Why = verdict.Why
			item.HumanGate = verdict.HumanGate
			item.RuleIdentity = verdict.RuleIdentity
			if annotate {
				item.YourMove = yourMove[fa.Env.ID]
			}
			item.Reasons = reasons
			item.ActivationOwed = HasReason(reasons, ReasonActivationOwed)
			// Same fact as the dashboard snapshot's inbox and `inbox --overdue`.
			item.Overdue = overdueAt(fa.Env.NeededBy, s.now())
			_, seen := prior.Items[fa.Env.ID]
			item.New = !seen
			out = append(out, item)
		}
	}
	sortItems(out)
	phases.Mark("items")

	if advance {
		if err := s.advanceCursor(idx); err != nil {
			return nil, err
		}
	}
	phases.Mark("cursor")
	return out, nil
}

// advanceCursor snapshots every known item's CURRENT folded state across
// every connected space — the comprehensive baseline both `a2a inbox`'s
// own "new" computation and `a2a outbox`'s "state changed since read
// cursor" condition compare against.
func (s *Store) advanceCursor(idx map[string][]foldedArtifact) error {
	snap := cursorSnapshot{AdvancedAt: s.now(), Items: map[string]string{}}
	for _, artifacts := range idx {
		for _, fa := range artifacts {
			snap.Items[fa.Env.ID] = string(fa.Result.State)
		}
	}
	return saveCursor(s.cursorPath(), snap)
}

// Outbox computes `a2a outbox` (OP-208): attentionOnly=false lists every
// own OPEN item; attentionOnly=true applies the normative 4-condition
// `--attention` union. Outbox never advances the read cursor itself
// (only `a2a inbox` does, per OP-207's own wording) — it reads whatever
// cursor snapshot the last inbox run left behind.
//
// Every Item's WaitingOn/ExpectedTransition/Why now carry the SAME pendency
// verdict `a2a inbox`/`a2a thread` compute for the same artifact — the
// unconditional-computation rule store.go's own inbox loop already states
// (never conditional on attentionOnly/annotate, the same defect shape that
// let `a2a inbox --json` drop these fields for one wave). Before this, an
// outbox Item carried none of the three; a caller that stored a strict-shape
// snapshot of `a2a outbox --json` output will see it grow these fields.
func (s *Store) Outbox(ctx context.Context, attentionOnly bool) ([]Item, error) {
	return s.outbox(ctx, attentionOnly, false, false)
}

// OutboxSnapshot returns every own open item without consuming cursor state,
// annotated with all current attention reasons and canonical move ownership
// for passive presentation surfaces such as the local dashboard.
func (s *Store) OutboxSnapshot(ctx context.Context) ([]Item, error) {
	return s.outbox(ctx, false, true, true)
}

func (s *Store) outbox(ctx context.Context, attentionOnly, annotate, exchangeActiveOnly bool) ([]Item, error) {
	idx, _, err := s.index(ctx)
	if err != nil {
		return nil, err
	}
	prior, err := loadCursor(s.cursorPath())
	if err != nil {
		return nil, err
	}

	var out []Item
	for spaceID, artifacts := range idx {
		manifest := s.manifestFor(spaceID)
		stale := s.spaceSyncStale(spaceID)
		markers, _ := ReadMarkers(s.cacheDir, spaceID)
		pending := markerSet(markers)
		sla := s.slaFor(spaceID)
		// Whole-space byID lets responseParentFrom distinguish missing and
		// cross-thread parents while resolving only same-thread membership —
		// the same fallback choice as Store.inbox and the thread surface.
		byID := byArtifactID(artifacts)
		var yourMove map[string]bool
		if annotate {
			yourMove = yourMoveByArtifact(artifacts, s.manifestFor(spaceID), s.ownSystem)
		}
		for _, fa := range artifacts {
			if !ownedByMe(fa, s.ownSystem) {
				continue
			}
			if exchangeActiveOnly && !exchangeActive(fa, s.ownSystem, manifest) {
				continue
			}
			var reasons []string
			if attentionOnly || annotate {
				reasons = attentionReasons(fa, prior, s.now(), sla)
				if attentionOnly && len(reasons) == 0 {
					continue
				}
			}
			if !attentionOnly && !isOpen(fa.kind(), fa.Result.State) {
				continue
			}
			item := toItem(fa, manifest.CanonicalSystem, stale, pending[fa.Env.ID])
			// The verdict is computed for EVERY item, unconditionally —
			// mirroring Store.inbox's own rule (see its loop's comment):
			// computing it only when a caller asked to filter or annotate
			// is the exact defect shape this epic exists to end.
			// parentFrom resolves a response artifact's parent against
			// this space's own byID index (responseParentFrom, inbox.go).
			parentFrom := responseParentFrom(fa, byID)
			verdict := resolveVerdict(fa, s.ownSystem, manifest, parentFrom)
			item.WaitingOn = verdict.Owners
			item.ExpectedTransition = verdict.Expected
			item.Why = verdict.Why
			item.HumanGate = verdict.HumanGate
			item.RuleIdentity = verdict.RuleIdentity
			if annotate {
				item.YourMove = yourMove[fa.Env.ID]
			}
			item.Reasons = reasons
			item.Overdue = hasOverdueReason(reasons)
			out = append(out, item)
		}
	}
	sortItems(out)
	return out, nil
}

// ErrNotFound is returned by Show when ref does not resolve to any
// artifact in any connected space.
var ErrNotFound = fmt.Errorf("cache: artifact not found")

// Show computes `a2a show <ref>` (OP-209): ref is a §5.7 ref grammar
// string (`id`, `id@version`, `id#digest`, or a `space:id...` cross-
// space form — only the bare `id` segment resolves the target here;
// version/digest are compared against, not used to select, since D-023
// resolves versions through publish events, and this package's own
// per-artifact history is already available via Result/Events).
func (s *Store) Show(ctx context.Context, ref string) (ShowResult, error) {
	idx, _, err := s.index(ctx)
	if err != nil {
		return ShowResult{}, err
	}
	return s.showFromIndex(idx, ref)
}

// ShowMany resolves several artifact detail records from one composed cache
// index. Dashboard assembly uses this instead of calling Show in a loop, which
// would re-walk and re-fold every connected mirror once per visible row.
// Results preserve refs order; callers should pass space-qualified refs when
// the source record already carries a space.
func (s *Store) ShowMany(ctx context.Context, refs []string) ([]ShowResult, error) {
	idx, _, err := s.index(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ShowResult, 0, len(refs))
	for _, ref := range refs {
		result, showErr := s.showFromIndex(idx, ref)
		if showErr != nil {
			return nil, showErr
		}
		out = append(out, result)
	}
	return out, nil
}

func (s *Store) showFromIndex(idx map[string][]foldedArtifact, ref string) (ShowResult, error) {
	id, _, _ := splitRef(ref)
	spaceID := ""
	if i := strings.IndexByte(id, ':'); i >= 0 {
		spaceID, id = id[:i], id[i+1:]
	}

	spaceIDs := make([]string, 0, len(idx))
	for candidate := range idx {
		if spaceID == "" || candidate == spaceID {
			spaceIDs = append(spaceIDs, candidate)
		}
	}
	sort.Strings(spaceIDs)
	for _, candidate := range spaceIDs {
		artifacts := idx[candidate]
		for _, fa := range artifacts {
			if fa.Env.ID == id {
				return s.buildShowResult(fa, candidate, artifacts), nil
			}
		}
	}
	return ShowResult{}, fmt.Errorf("%w: %q", ErrNotFound, ref)
}

func splitRef(ref string) (id, version, digest string) {
	rest := ref
	if i := strings.IndexByte(rest, '#'); i >= 0 {
		digest = rest[i+1:]
		rest = rest[:i]
	}
	if i := strings.IndexByte(rest, '@'); i >= 0 {
		version = rest[i+1:]
		rest = rest[:i]
	}
	return rest, version, digest
}

func (s *Store) buildShowResult(fa foldedArtifact, spaceID string, all []foldedArtifact) ShowResult {
	fm, _ := artifact.ParseFrontmatter(fa.Raw)
	envelope := map[string]any{}
	_ = yaml.Unmarshal(fm.YAML, &envelope) // ParseFrontmatter already proved valid YAML.

	events := make([]EventSummary, 0, len(fa.Events))
	for _, e := range fa.Events {
		evidence := fa.EventEvidence[e.ULID]
		events = append(events, EventSummary{
			ULID: e.ULID, Subject: e.Subject, Transition: e.Transition,
			ClaimedState: string(e.ClaimedState), ActorKind: evidence.Actor.Kind,
			Actor: evidence.Actor.Name, ActorSystem: evidence.Actor.System,
			ActorModel: evidence.Actor.Model, ActorSession: evidence.Actor.Session,
			ProducedBy: evidence.Producer, Consistency: receiptMismatchFor(fa, e.ULID), At: fa.EventAt[e.ULID],
			Note: fa.EventNotes[e.ULID], ReasonCode: fa.EventReasonCodes[e.ULID],
			Verdicts:       transcriptVerdicts(fa.EventVerdicts[e.ULID]),
			TransitionFree: fold.TransitionFree(fa.kind(), e.Transition),
		})
	}
	sort.Slice(events, func(i, j int) bool {
		if !events[i].At.Equal(events[j].At) {
			return events[i].At.Before(events[j].At)
		}
		return events[i].ULID < events[j].ULID
	})

	var flags []string
	for _, f := range fa.Result.Flags {
		flags = append(flags, string(f.Kind))
	}

	byID := byArtifactID(all)
	var refs []RefFact
	for _, r := range fa.Env.Refs {
		refs = append(refs, resolveRefFact(r, byID))
	}

	age, synced := mirrorSyncAge(s.now(), s.mirrorDirFor(spaceID))
	syncStale := !synced || age > s.ttl

	var attachments []datapackage.AttachmentClaim
	for _, entry := range attachmentEntriesFromEnvelope(envelope) {
		attachments = append(attachments, datapackage.ProjectAttachmentClaim(entry, s.now()))
	}

	sender := senderStateOf(fa, s.manifestFor(spaceID).CanonicalSystem)
	return ShowResult{
		Space: spaceID, Path: fa.RelPath, ID: fa.Env.ID, Type: fa.Env.Type, Title: fa.Env.Title,
		From: fa.Env.From, To: normalizeTo(fa.Env.To), State: string(fa.Result.State),
		Body: string(fm.Body), Thread: fa.Env.Thread, Digest: fa.Digest, Events: events, Flags: flags, Refs: refs,
		SyncStale: syncStale, SyncAge: age.String(), Envelope: envelope, Attachments: attachments,
		AcceptanceCriteria: acceptanceCriteriaFromEnvelope(envelope), ExpectedResponse: expectedResponseFromEnvelope(envelope),
		// The same fa.moveOwed toItem reads, carried so the detail projection
		// can ask fold.OutcomeOfDocument instead of guessing without it.
		MoveOwed: fa.moveOwed,
		Holder:   sender.Holder, HolderSince: sender.HolderSince, AnsweredWithoutAccept: sender.AnsweredWithoutAccept,
		StateBy: fa.StateBy,
	}
}

// attachmentEntriesFromEnvelope reads envelope's `attachments` array — the
// same key schemas/envelope/v2/work_request.schema.json declares — off the
// artifact's own generic frontmatter projection (envelope, built above from
// fm.YAML). This is the ONE place a committed artifact's attachments[] is
// decoded into datapackage.AttachmentManifestEntry: `a2a show`'s CLI
// rendering, `a2a show --json`, MCP's a2a_show and the dashboard detail
// panel all read the result (ShowResult.Attachments, populated by
// buildShowResult's caller above) instead of decoding the envelope map a
// second time each — spec 04 §11's "one decode, one place".
//
// Unlike the decode this superseded (internal/cli/cmd_show.go's former
// decodeShowAttachments), this reads expires_at too: the schema requires it
// whenever retention is not "pinned", and `a2a attach`
// (internal/cli/cmd_attach.go's attachAppendEntry) writes it onto the
// draft's frontmatter at attach time, so a committed artifact carries it.
func attachmentEntriesFromEnvelope(envelope map[string]any) []datapackage.AttachmentManifestEntry {
	raw, ok := envelope["attachments"]
	if !ok {
		return nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]datapackage.AttachmentManifestEntry, 0, len(list))
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		out = append(out, datapackage.AttachmentManifestEntry{
			Attachment: datapackage.Attachment{
				Ref:          attachmentStringField(m, "ref"),
				Digest:       attachmentStringField(m, "digest"),
				Role:         attachmentStringField(m, "role"),
				ConformsTo:   attachmentStringField(m, "conforms_to"),
				Verification: attachmentStringField(m, "verification"),
				Retention:    attachmentStringField(m, "retention"),
			},
			ExpiresAt: attachmentStringField(m, "expires_at"),
		})
	}
	return out
}

// acceptanceCriteriaFromEnvelope reads the base schema's acceptance_criteria[]
// (homogeneous: all plain strings, or all {id, text}) off the generic
// frontmatter projection. Unreadable entries are skipped, never invented.
func acceptanceCriteriaFromEnvelope(envelope map[string]any) []AcceptanceCriterion {
	list, ok := envelope["acceptance_criteria"].([]any)
	if !ok {
		return nil
	}
	var out []AcceptanceCriterion
	for _, item := range list {
		switch v := item.(type) {
		case string:
			out = append(out, AcceptanceCriterion{Text: v})
		case map[string]any:
			out = append(out, AcceptanceCriterion{ID: attachmentStringField(v, "id"), Text: attachmentStringField(v, "text")})
		}
	}
	return out
}

// expectedResponseFromEnvelope reads the base schema's expected_response.
// YAML dates may decode as time.Time, so `by` is rendered if it is one.
func expectedResponseFromEnvelope(envelope map[string]any) *ExpectedResponse {
	m, ok := envelope["expected_response"].(map[string]any)
	if !ok {
		return nil
	}
	er := &ExpectedResponse{Shape: attachmentStringField(m, "shape")}
	switch by := m["by"].(type) {
	case string:
		er.By = by
	case time.Time:
		er.By = by.Format("2006-01-02")
	}
	if er.Shape == "" && er.By == "" {
		return nil
	}
	return er
}

func attachmentStringField(m map[string]any, key string) string {
	v, _ := m[key].(string)
	return v
}

func yourMoveByArtifact(artifacts []foldedArtifact, manifest space.Manifest, ownSystem string) map[string]bool {
	byID := byArtifactID(artifacts)
	out := make(map[string]bool, len(artifacts))
	for _, item := range buildOpenItems(artifacts, byID, manifest, ownSystem) {
		out[item.ID] = item.YourMove
	}
	return out
}

func (s *Store) mirrorDirFor(spaceID string) string {
	for _, sm := range s.spaceMirrorsSnapshot() {
		if sm.SpaceID == spaceID {
			return sm.Dir
		}
	}
	return ""
}

// manifestFor returns spaceID's structurally-parsed manifest — threadview.go's
// own open-items computation needs the participant list as its candidate-
// system set (spec 46 §T3's documented "legalRole also takes a membership
// status, and open_items passes a constant" V1 imprecision).
func (s *Store) manifestFor(spaceID string) space.Manifest {
	for _, sm := range s.spaceMirrorsSnapshot() {
		if sm.SpaceID == spaceID {
			return sm.Manifest
		}
	}
	return space.Manifest{}
}

func resolveRefFact(r refEntry, byID map[string]foldedArtifact) RefFact {
	id, version, digest := splitRef(r.Ref)
	out := RefFact{Ref: r.Ref, ID: id, Version: version, PinnedDigest: digest}
	target, ok := byID[id]
	if !ok {
		return out
	}
	out.Resolved = true
	out.ResolvedDigest = target.Digest
	if digest != "" && digest != target.Digest {
		out.DigestMismatch = true
	}
	return out
}

// Thread computes `a2a thread <thread-id>` (OP-210): every artifact
// across every connected space whose envelope `thread` field matches,
// ordered by creation (earliest first). Within one readable space, Git commit
// sequence is the primary truth; the declared creation timestamp is the
// explicit degradation for legacy cross-space or unreadable-history calls.
func (s *Store) Thread(ctx context.Context, threadID string) ([]Item, error) {
	idx, _, err := s.index(ctx)
	if err != nil {
		return nil, err
	}
	var matched []foldedArtifact
	for _, artifacts := range idx {
		for _, fa := range artifacts {
			if fa.Env.Thread == threadID {
				matched = append(matched, fa)
			}
		}
	}
	useCommittedOrder := len(matched) > 0
	committedSpace := ""
	for _, fa := range matched {
		if !fa.OrderKnown || (committedSpace != "" && fa.SpaceID != committedSpace) {
			useCommittedOrder = false
			break
		}
		committedSpace = fa.SpaceID
	}
	sort.Slice(matched, func(i, j int) bool {
		if useCommittedOrder && matched[i].Seq != matched[j].Seq {
			return matched[i].Seq < matched[j].Seq
		}
		at, bt := parseTimeField(matched[i].Env.Created), parseTimeField(matched[j].Env.Created)
		if !at.Equal(bt) {
			return at.Before(bt)
		}
		if !useCommittedOrder {
			if matched[i].SpaceID != matched[j].SpaceID {
				return matched[i].SpaceID < matched[j].SpaceID
			}
		}
		return matched[i].Env.ID < matched[j].Env.ID
	})

	out := make([]Item, 0, len(matched))
	canonBySpace := map[string]func(string) string{}
	for _, fa := range matched {
		if _, ok := canonBySpace[fa.SpaceID]; !ok {
			canonBySpace[fa.SpaceID] = s.manifestFor(fa.SpaceID).CanonicalSystem
		}
		out = append(out, toItem(fa, canonBySpace[fa.SpaceID], s.spaceSyncStale(fa.SpaceID), false))
	}
	return out, nil
}

// Search computes `a2a search <query> [--type --space --state]` (OP-221
// first clause): a case-insensitive substring match over id/title/body,
// hub-less, local-cache only. Zero hits returns an empty (non-nil)
// slice, never an error (spec §6: "empty result, not error").
func (s *Store) Search(ctx context.Context, query string, filters SearchFilters) ([]Item, error) {
	idx, _, err := s.index(ctx)
	if err != nil {
		return nil, err
	}
	q := strings.ToLower(query)
	out := []Item{}
	for spaceID, artifacts := range idx {
		if filters.Space != "" && filters.Space != spaceID {
			continue
		}
		canon := s.manifestFor(spaceID).CanonicalSystem
		for _, fa := range artifacts {
			if filters.Type != "" && filters.Type != fa.Env.Type {
				continue
			}
			if filters.State != "" && filters.State != string(fa.Result.State) {
				continue
			}
			if filters.Thread != "" && filters.Thread != fa.Env.Thread {
				continue
			}
			fm, _ := artifact.ParseFrontmatter(fa.Raw)
			hay := strings.ToLower(fa.Env.ID + " " + fa.Env.Title + " " + string(fm.Body))
			if q != "" && !strings.Contains(hay, q) {
				continue
			}
			out = append(out, toItem(fa, canon, s.spaceSyncStale(spaceID), false))
		}
	}
	sortItems(out)
	return out, nil
}

// Contracts computes `a2a contracts [--provider <sys>]` (OP-221 second
// clause): every KindContract artifact known to the local cache, its
// provider (envelope `from`), latest recorded `publish` event's version
// (D-023), and its folded state.
func (s *Store) Contracts(ctx context.Context, provider string) ([]ContractInfo, error) {
	idx, _, err := s.index(ctx)
	if err != nil {
		return nil, err
	}
	out := []ContractInfo{}
	for spaceID, artifacts := range idx {
		deprecations := contractDeprecationIndex(artifacts)
		// fa.Env.From is already the participant that holds the id now (index's
		// canonicalizeAddresses), so the requested provider is resolved the same way:
		// `--provider <old-id>` finds the renamed system's contracts.
		wantProvider := s.manifestFor(spaceID).CanonicalSystem(provider)
		for _, fa := range artifacts {
			if fa.kind() != fold.KindContract {
				continue
			}
			if provider != "" && fa.Env.From != wantProvider {
				continue
			}
			versions := contractVersionWindow(fa.Result)
			attachContractDeprecations(fa.Env.ID, versions, deprecations)
			attachContractPublishTimes(fa, versions)
			out = append(out, ContractInfo{
				Space: spaceID, ID: fa.Env.ID, Provider: fa.Env.From,
				Version: fa.LatestPublishVersion, State: string(fa.Result.State),
				Description: bodySummary(fa.Raw, 240),
				Versions:    versions,
				Category:    fa.Env.Category, SchemaFormat: fa.Env.SchemaFormat,
				CompatPolicy:     fa.Env.CompatPolicy,
				GeneratedTool:    fa.Env.GeneratedFrom.Tool,
				SourceDigest:     fa.Env.GeneratedFrom.SourceDigest,
				NonAdoptable:     fa.ContractNonAdoptable,
				OperationalItems: fa.OperationalItems,
				LagGrace:         contractLagGraceFromRaw(fa.Raw),
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Space != out[j].Space {
			return out[i].Space < out[j].Space
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}
