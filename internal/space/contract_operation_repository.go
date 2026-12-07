package space

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/ydnikolaev/a2ahub/internal/artifact"
	"github.com/ydnikolaev/a2ahub/internal/contract"
	"github.com/ydnikolaev/a2ahub/internal/host"
	"github.com/ydnikolaev/a2ahub/internal/version"
	"gopkg.in/yaml.v3"
)

const maxContractPublicationEstablishments = 256

// ContractPublicationRepository is the production authoritative-main and
// planning adapter. Refresh pins one origin/main object; every later read in
// that publication invocation proves the ref still names that object.
// ContractPublicationRepository is part of the public package API.
type ContractPublicationRepository struct {
	repoDir   string
	remoteURL string
	// credential authenticates RefreshContractPublicationMain's fetch. Empty
	// is legitimate (a public space refreshes tokenless) but no longer
	// accidental — see CloneOrFetch's own doc.
	credential        host.Credential
	manifestValidator ManifestValidator
	historyValidator  ContractHistoryDocumentValidator

	mu     sync.Mutex
	anchor string

	// histories remembers verified publication histories for this repository
	// value's lifetime, which is one command invocation.
	histories contractPublicationHistoryCache
}

// contractPublicationHistoryCache memoizes publicationHistoryAt per (anchor
// commit, contract id). The key is safe because an anchor is an immutable
// commit: the history reachable from it cannot change when a ref moves, so
// callers that must notice a moved ref check the ref themselves (see
// ContractPublicationRepository.publicationHistory). Only successes are kept —
// an error may be transient, and remembering one would turn it into a verdict.
// Entries are cloned on the way in and on the way out, so no caller can edit
// what the next caller reads. The zero value is ready to use and safe for
// concurrent use; it is never a package global.
type contractPublicationHistoryCache struct {
	mu      sync.Mutex
	entries map[string][]HistoricalSnapshot
	// requests and misses count reads asked for and walks actually performed.
	// They are the hook that lets a test say "read once per (anchor,
	// contract)" as numbers rather than by timing.
	requests, misses atomic.Int64
}

func contractPublicationHistoryKey(anchor, contractID string) string {
	return anchor + "\x00" + contractID
}

func (c *contractPublicationHistoryCache) load(anchor, contractID string) ([]HistoricalSnapshot, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	history, ok := c.entries[contractPublicationHistoryKey(anchor, contractID)]
	if !ok {
		return nil, false
	}
	return cloneHistoricalSnapshots(history), true
}

func (c *contractPublicationHistoryCache) store(anchor, contractID string, history []HistoricalSnapshot) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string][]HistoricalSnapshot)
	}
	c.entries[contractPublicationHistoryKey(anchor, contractID)] = cloneHistoricalSnapshots(history)
}

// read returns the history at anchor, walking it only on the first request for
// the pair. Two goroutines that miss together both walk; the answers are equal
// because the anchor is immutable, so the last store wins harmlessly.
func (c *contractPublicationHistoryCache) read(ctx context.Context, repoDir, anchor, contractID string, validator ContractHistoryDocumentValidator) ([]HistoricalSnapshot, error) {
	c.requests.Add(1)
	if history, ok := c.load(anchor, contractID); ok {
		return history, nil
	}
	c.misses.Add(1)
	history, err := publicationHistoryAt(ctx, repoDir, anchor, contractID, validator)
	if err != nil {
		return nil, err
	}
	c.store(anchor, contractID, history)
	return history, nil
}

func cloneHistoricalSnapshots(history []HistoricalSnapshot) []HistoricalSnapshot {
	clones := make([]HistoricalSnapshot, len(history))
	for index, snapshot := range history {
		clones[index] = cloneHistoricalSnapshot(snapshot)
	}
	return clones
}

// NewContractPublicationRepository is part of the public package API.
func NewContractPublicationRepository(repoDir, remoteURL string, credential host.Credential, manifestValidator ManifestValidator, historyValidator ContractHistoryDocumentValidator) (*ContractPublicationRepository, error) {
	if strings.TrimSpace(repoDir) == "" || strings.TrimSpace(remoteURL) == "" || manifestValidator == nil || historyValidator == nil {
		return nil, fmt.Errorf("%w: repository, remote and validators are required", ErrContractPublicationInvalid)
	}
	return &ContractPublicationRepository{
		repoDir: repoDir, remoteURL: remoteURL, credential: credential,
		manifestValidator: manifestValidator, historyValidator: historyValidator,
	}, nil
}

// RefreshContractPublicationMain is part of the public package API.
func (r *ContractPublicationRepository) RefreshContractPublicationMain(ctx context.Context) (string, error) {
	if r == nil {
		return "", ErrContractPublicationInvalid
	}
	if err := CloneOrFetch(ctx, r.repoDir, r.remoteURL, r.credential); err != nil {
		return "", err
	}
	commit, err := contractGitResolveCommit(ctx, r.repoDir, contractAuthoritativeMainRef)
	if err != nil {
		return "", err
	}
	r.mu.Lock()
	r.anchor = commit
	r.mu.Unlock()
	return commit, nil
}

// ResolveContractPublicationTarget is part of the public package API.
func (r *ContractPublicationRepository) ResolveContractPublicationTarget(ctx context.Context, contractID, target string) (ContractPublicationCompletion, bool, error) {
	anchor, err := r.authoritativeAnchor(ctx)
	if err != nil {
		return ContractPublicationCompletion{}, false, err
	}
	history, err := r.publicationHistory(ctx, anchor, contractID)
	if err != nil {
		return ContractPublicationCompletion{}, false, err
	}
	for index := range history {
		if history[index].Version != target {
			continue
		}
		return ContractPublicationCompletion{
			Snapshot: history[index], PublishedBefore: publishedBefore(history, index),
		}, true, nil
	}
	return ContractPublicationCompletion{}, false, nil
}

// LookupContractPublicationIntent is part of the public package API.
func (r *ContractPublicationRepository) LookupContractPublicationIntent(ctx context.Context, contractID, intentKey string) (ContractPublicationIntentLookup, error) {
	anchor, err := r.authoritativeAnchor(ctx)
	if err != nil {
		return ContractPublicationIntentLookup{}, err
	}
	history, err := r.publicationHistory(ctx, anchor, contractID)
	if err != nil {
		return ContractPublicationIntentLookup{}, err
	}
	matches := make([]ContractPublicationCompletion, 0, 1)
	for index, snapshot := range history {
		var event contractHistoricalEvent
		if err := yaml.Unmarshal(snapshot.PublishEventRaw, &event); err != nil {
			return ContractPublicationIntentLookup{}, fmt.Errorf("%w: decode historical publication event", ErrContractHistoryInvalid)
		}
		if event.Schema == "event/v2" && event.Publication.IntentKey == intentKey {
			matches = append(matches, ContractPublicationCompletion{
				Snapshot: snapshot, PublishedBefore: publishedBefore(history, index),
			})
		}
	}
	if matches == nil {
		matches = []ContractPublicationCompletion{}
	}
	return ContractPublicationIntentLookup{Matches: matches, Exhaustive: true}, nil
}

// ReadContractPublicationPlanningContext is part of the public package API.
func (r *ContractPublicationRepository) ReadContractPublicationPlanningContext(ctx context.Context, request ContractPublicationPlanningRequest) (ContractPublicationPlanningContext, error) {
	if r == nil || request.System == "" || request.ContractID == "" || request.Candidate.ContractID() != request.ContractID {
		return ContractPublicationPlanningContext{}, ErrContractPublicationInvalid
	}
	anchor := request.AuthoritativeCommit
	if anchor == "" {
		var err error
		anchor, err = contractGitResolveCommit(ctx, r.repoDir, contractAuthoritativeMainRef)
		if err != nil {
			return ContractPublicationPlanningContext{}, err
		}
	} else {
		pinned, err := r.authoritativeAnchor(ctx)
		if err != nil || pinned != anchor {
			return ContractPublicationPlanningContext{}, fmt.Errorf("%w: planning anchor changed", ErrOperationConflict)
		}
	}
	manifestFile, err := contractGitReadPath(ctx, r.repoDir, anchor, "space.yaml", maxConfigBytes)
	if err != nil {
		return ContractPublicationPlanningContext{}, err
	}
	manifest, err := LoadManifest(ctx, manifestFile.Raw, r.manifestValidator)
	if err != nil {
		return ContractPublicationPlanningContext{}, err
	}
	history, err := r.publicationHistory(ctx, anchor, request.ContractID)
	if err != nil {
		return ContractPublicationPlanningContext{}, err
	}
	published := make([]contract.PublishedContract, 0, len(history))
	for _, snapshot := range history {
		published = append(published, historicalPublishedContract(snapshot))
	}
	root, err := canonicalContractPublicationRoot(request.System, manifest.OwnedPreviousIDs(request.System), request.ContractID)
	if err != nil {
		return ContractPublicationPlanningContext{}, err
	}
	prior := selectPublicationMutationBaseline(history)
	preconditions := make(map[string]MutationPrecondition)
	mutationBaseline := contract.PublishedContract{}
	if prior != nil {
		mutationBaseline = historicalPublishedContract(*prior)
		descriptor := prior.file(contract.DescriptorPath)
		if descriptor.Path == "" || !validContractPublicationGitMode(descriptor.Mode) || len(descriptor.Raw) == 0 {
			return ContractPublicationPlanningContext{}, fmt.Errorf("%w: prior descriptor precondition is invalid", ErrContractHistoryInvalid)
		}
		preconditions[contract.DescriptorPath] = MutationPrecondition{Digest: artifact.Digest(descriptor.Raw), Mode: descriptor.Mode}
		for _, entry := range prior.CarriedSet.Entries {
			file := prior.file(entry.Path)
			if file.Path == "" || (file.Mode != "100644" && file.Mode != "100755") {
				return ContractPublicationPlanningContext{}, fmt.Errorf("%w: prior sidecar mode is invalid", ErrContractHistoryInvalid)
			}
			preconditions[entry.Path] = MutationPrecondition{Digest: prior.CarriedSet.PerFileDigest[entry.Path], Mode: file.Mode}
		}
	}
	assertion := ""
	if generated := request.Candidate.Descriptor().GeneratedFrom; generated != nil {
		assertion = generated.SourceDigest
	}
	currentDescriptor, err := contractDescriptorDigestAt(ctx, r.repoDir, anchor, path.Join(root, contract.DescriptorPath))
	if err != nil {
		return ContractPublicationPlanningContext{}, err
	}
	return ContractPublicationPlanningContext{
		AuthoringFloor: manifest.MinBinaryVersion, ContractRoot: root, BaseCommitSHA: anchor,
		Published: published, SourceDigestAssertion: assertion,
		Warnings: []contract.Finding{}, Violations: []contract.Finding{}, PriorDeclaredSidecars: preconditions,
		MutationBaseline: mutationBaseline, CurrentDescriptorDigest: currentDescriptor,
	}, nil
}

// contractDescriptorDigestAt reads the descriptor as authoritative main
// carries it, returning "" when main has none. Absence is a legitimate state
// (nothing has landed at the contract root yet), so it is reported rather than
// raised — unlike contractGitReadPath, which treats a missing path as invalid
// history because every caller there is walking a commit that must have one.
func contractDescriptorDigestAt(ctx context.Context, repoDir, commit, name string) (string, error) {
	entry, found, err := contractGitExactTreeEntry(ctx, repoDir, commit, name)
	if err != nil || !found {
		return "", err
	}
	if contractGitCandidateKind(entry) != contract.CandidateRegular {
		return "", fmt.Errorf("%w: %q on main is not a regular file", ErrContractUnsafeEntry, name)
	}
	raw, err := contractGitReadBlob(ctx, repoDir, entry, contract.MaxFileBytes)
	if err != nil {
		return "", err
	}
	return artifact.Digest(raw), nil
}

func (r *ContractPublicationRepository) authoritativeAnchor(ctx context.Context) (string, error) {
	r.mu.Lock()
	anchor := r.anchor
	r.mu.Unlock()
	if !validRemoteRecoveryOID(anchor) {
		return "", fmt.Errorf("%w: authoritative main is not pinned", ErrOperationConflict)
	}
	current, err := contractGitResolveCommit(ctx, r.repoDir, contractAuthoritativeMainRef)
	if err != nil || current != anchor {
		return "", fmt.Errorf("%w: authoritative main changed during publication", ErrOperationConflict)
	}
	return anchor, nil
}

func (r *ContractPublicationRepository) publicationHistory(ctx context.Context, anchor, contractID string) ([]HistoricalSnapshot, error) {
	current, err := contractGitResolveCommit(ctx, r.repoDir, contractAuthoritativeMainRef)
	if err != nil || current != anchor {
		return nil, fmt.Errorf("%w: publication history anchor changed", ErrOperationConflict)
	}
	history, err := r.histories.read(ctx, r.repoDir, anchor, contractID, r.historyValidator)
	if err != nil {
		return nil, err
	}
	current, err = contractGitResolveCommit(ctx, r.repoDir, contractAuthoritativeMainRef)
	if err != nil || current != anchor {
		return nil, fmt.Errorf("%w: publication history anchor changed", ErrOperationConflict)
	}
	return history, nil
}

// PublishedContractVersion is one version-bearing publication of a contract:
// the version its publish event names and the first-parent commit that added
// that event, which is the commit whose tree carries the published package.
// PublishedContractVersion is part of the public package API.
type PublishedContractVersion struct {
	Version   string
	CommitSHA string
}

// PublishedContractVersionsAt reads which versions of a contract are
// published as of anchor, from history: the version of every publish event for
// contractID that anchor's first-parent history ADDED, oldest first. It is the
// walk the publication planner reads its history through
// (publicationHistoryAt), so a caller that judges a publication's baseline
// (the local land check, the merge-side compatibility check) sees the same
// versions the planner does.
//
// History, not the tree: an event the tree later dropped still published its
// version. Events are decoded, never matched as text, so a subject spelled
// with a YAML escape is still the contract. A versionless publish event (the
// standing-artifact lifecycle's) publishes no version. A non-canonical or
// repeated version, or more than maxContractPublicationEstablishments of them,
// is invalid history and an error, never a shorter list.
//
// It lists versions only: it does not validate each publication's snapshot,
// which publicationHistoryAt does before the planner may use one.
// PublishedContractVersionsAt is part of the public package API.
func PublishedContractVersionsAt(ctx context.Context, repoDir, anchor, contractID string) ([]PublishedContractVersion, error) {
	parsedID, err := artifact.ParseID(contractID)
	if err != nil || parsedID.Prefix != "XC" || parsedID.Class != artifact.ClassStanding {
		return nil, fmt.Errorf("%w: %q", ErrContractInvalidReference, contractID)
	}
	commit, err := contractGitResolveCommit(ctx, repoDir, anchor)
	if err != nil {
		return nil, err
	}
	return publishedContractVersionsAt(ctx, repoDir, commit, contractID)
}

// publicationHistoryAt reads every published version of a contract as of
// anchor, oldest first, each one verified. It is ONE pass: one git log for the
// events, one rev-list for the descriptor, and one long-lived blob reader for
// everything the pass reads, however many commits or versions there are. The
// first version that cannot be resolved fails the whole history.
func publicationHistoryAt(ctx context.Context, repoDir, anchor, contractID string, validator ContractHistoryDocumentValidator) (history []HistoricalSnapshot, err error) {
	reader := newContractGitBatchReader(ctx, repoDir)
	defer closeContractGitBatchReader(reader, &err)
	events, err := scanContractPublishEvents(ctx, repoDir, anchor, contractID, reader)
	if err != nil {
		return nil, err
	}
	published, err := publishedVersionsFromEvents(events)
	if err != nil {
		return nil, err
	}
	history = make([]HistoricalSnapshot, 0, len(published))
	if len(published) == 0 {
		return history, nil
	}
	versions := make([]string, 0, len(published))
	for _, publication := range published {
		versions = append(versions, publication.Version)
	}
	descriptorPath, err := contractHistoryDescriptorPath(contractID, anchor, validator)
	if err != nil {
		return nil, err
	}
	err = visitScannedContractVersions(ctx, repoDir, reader, anchor, descriptorPath, contractID, versions, validator, events, func(result *HistoricalResolution) error {
		if result.Err != nil {
			return result.Err
		}
		history = append(history, cloneHistoricalSnapshot(result.Snapshot))
		return nil
	})
	if err != nil {
		return nil, err
	}
	return history, nil
}

// publishedContractVersionsAt is PublishedContractVersionsAt over an anchor
// that is already a resolved commit.
func publishedContractVersionsAt(ctx context.Context, repoDir, anchor, contractID string) (published []PublishedContractVersion, err error) {
	reader := newContractGitBatchReader(ctx, repoDir)
	defer closeContractGitBatchReader(reader, &err)
	events, err := scanContractPublishEvents(ctx, repoDir, anchor, contractID, reader)
	if err != nil {
		return nil, err
	}
	return publishedVersionsFromEvents(events)
}

// contractPublishEvent is one publish event for the contract being read, as
// the single walk found it: where it was added and which version it names.
type contractPublishEvent struct {
	Commit  string
	Parent  string
	Entry   contractGitTreeEntry
	Version string
}

// scanContractPublishEvents returns the publish events whose subject is
// contractID, in history order (oldest commit first, paths sorted within a
// commit). Under a render-scoped memo (WithContractGitCache) the history is
// walked and decoded ONCE per mirror and anchor and every contract is answered
// from that index (contract_publish_index.go); with no memo, or past the memo's
// budget, it is scanContractPublishEventsPerContract, which is also the oracle
// the index is tested against. Both return the same events, in the same order,
// with the same errors.
func scanContractPublishEvents(ctx context.Context, repoDir, anchor, contractID string, reader *contractGitBatchReader) ([]contractPublishEvent, error) {
	index, shared, err := sharedContractPublishIndex(ctx, repoDir, anchor, reader)
	if err != nil {
		return nil, err
	}
	if shared {
		return index.eventsFor(contractID), nil
	}
	return scanContractPublishEventsPerContract(ctx, repoDir, anchor, contractID, reader)
}

// scanContractPublishEventsPerContract runs the event walk once and decodes every event
// file it added, returning the publish events whose subject is contractID, in
// history order (oldest commit first, paths sorted within a commit). Events are
// decoded, never matched as text, and one that does not decode is not this
// contract's: strictness belongs to the git records, not to unrelated events.
func scanContractPublishEventsPerContract(ctx context.Context, repoDir, anchor, contractID string, reader *contractGitBatchReader) ([]contractPublishEvent, error) {
	commits, err := contractPublishEventWalk(ctx, repoDir, anchor)
	if err != nil {
		return nil, err
	}
	events := make([]contractPublishEvent, 0)
	for _, commit := range commits {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for _, entry := range commit.Events {
			raw, err := reader.readBlob(ctx, entry, contract.MaxFileBytes)
			if err != nil {
				return nil, err
			}
			var event contractHistoricalEvent
			if yaml.Unmarshal(raw, &event) != nil || event.Subject != contractID || event.Transition != "publish" {
				continue
			}
			events = append(events, contractPublishEvent{Commit: commit.Commit, Parent: commit.Parent, Entry: entry, Version: event.Version})
		}
	}
	return events, nil
}

// publishedVersionsFromEvents lists the versions the scanned events publish.
func publishedVersionsFromEvents(events []contractPublishEvent) ([]PublishedContractVersion, error) {
	published := make([]PublishedContractVersion, 0)
	seen := make(map[string]struct{})
	for _, event := range events {
		// The standing-artifact lifecycle uses a versionless publish event
		// when a contract descriptor first enters the space. Only P6's
		// version-bearing publish events establish immutable versions.
		if event.Version == "" {
			continue
		}
		canonical, err := version.Canonical(event.Version)
		if err != nil || canonical != event.Version {
			return nil, fmt.Errorf("%w: publication event has invalid version", ErrContractHistoryInvalid)
		}
		if _, duplicate := seen[event.Version]; duplicate {
			return nil, fmt.Errorf("%w: duplicate publication version %s", ErrContractHistoryInvalid, event.Version)
		}
		seen[event.Version] = struct{}{}
		published = append(published, PublishedContractVersion{Version: event.Version, CommitSHA: event.Commit})
		if len(published) > maxContractPublicationEstablishments {
			return nil, fmt.Errorf("%w: contract has more than %d publications", ErrContractBoundedResult, maxContractPublicationEstablishments)
		}
	}
	return published, nil
}

// contractHistoryDescriptorPath validates the reference a verified read is
// about and names where its descriptor lives.
func contractHistoryDescriptorPath(contractID, anchor string, validator ContractHistoryDocumentValidator) (string, error) {
	parsedID, err := artifact.ParseID(contractID)
	if err != nil || parsedID.Prefix != "XC" || parsedID.Class != artifact.ClassStanding ||
		!validRemoteRecoveryOID(anchor) || validator == nil {
		return "", ErrContractInvalidReference
	}
	layout, err := NewLayout(parsedID.System)
	if err != nil {
		return "", ErrContractInvalidReference
	}
	return layout.ProvidesContract(parsedID.Slug), nil
}

// visitContractVersionsAt is the streaming historical read used by projection
// callers. It walks the authoritative first-parent event and descriptor
// history once, then materializes at most one exact immutable package at a
// time. Raw byte views are scrubbed immediately after the visitor returns.
func visitContractVersionsAt(ctx context.Context, repoDir, anchor, contractID string, requestedVersions []string, validator ContractHistoryDocumentValidator, visit func(*HistoricalResolution) error) (err error) {
	if visit == nil {
		return ErrContractInvalidReference
	}
	descriptorPath, err := contractHistoryDescriptorPath(contractID, anchor, validator)
	if err != nil {
		return err
	}
	reader := newContractGitBatchReader(ctx, repoDir)
	defer closeContractGitBatchReader(reader, &err)
	events, err := scanContractPublishEvents(ctx, repoDir, anchor, contractID, reader)
	if err != nil {
		return err
	}
	return visitScannedContractVersions(ctx, repoDir, reader, anchor, descriptorPath, contractID, requestedVersions, validator, events, visit)
}

// visitScannedContractVersions resolves the requested versions against events
// that one walk already produced, so a caller that needed the event list first
// (publicationHistoryAt) does not walk twice.
func visitScannedContractVersions(
	ctx context.Context,
	repoDir string,
	reader *contractGitBatchReader,
	anchor, descriptorPath, contractID string,
	requestedVersions []string,
	validator ContractHistoryDocumentValidator,
	events []contractPublishEvent,
	visit func(*HistoricalResolution) error,
) error {
	descriptorHistory, err := contractDescriptorHistory(ctx, repoDir, anchor, descriptorPath)
	if err != nil {
		return err
	}
	requested := make(map[string]struct{}, len(requestedVersions))
	for _, requestedVersion := range requestedVersions {
		requested[requestedVersion] = struct{}{}
	}
	establishments := make(map[string][]contractEstablishment, len(requestedVersions))
	for _, event := range events {
		if _, wanted := requested[event.Version]; !wanted {
			continue
		}
		establishments[event.Version] = append(establishments[event.Version], contractEstablishment{
			CommitSHA: event.Commit, Parent: event.Parent, EventPath: event.Entry.Path,
			EventMode: event.Entry.Mode, EventOID: event.Entry.OID,
		})
	}

	for _, requestedVersion := range requestedVersions {
		if err := ctx.Err(); err != nil {
			return err
		}
		result := HistoricalResolution{Version: requestedVersion}
		switch candidates := establishments[requestedVersion]; {
		case len(candidates) == 0:
			result.Err = ErrContractNotPublished
		case len(candidates) != 1:
			result.Err = fmt.Errorf("%w: duplicate establishment", ErrContractHistoryInvalid)
		default:
			candidate, err := validateHistoricalContractEstablishment(ctx, repoDir, reader, anchor, descriptorPath, contractID, requestedVersion, descriptorHistory, candidates[0], validator)
			if err != nil {
				result.Err = err
				break
			}
			result.Snapshot, result.Err = readHistoricalContractSnapshot(ctx, repoDir, reader, descriptorPath, candidate)
		}
		if result.Err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
		}
		visitErr := func() error {
			defer releaseHistoricalResolution(&result)
			return visit(&result)
		}()
		if visitErr != nil {
			return visitErr
		}
	}
	return nil
}

func validateHistoricalContractEstablishment(
	ctx context.Context,
	repoDir string,
	reader *contractGitBatchReader,
	anchor, descriptorPath, contractID, requestedVersion string,
	descriptorHistory map[string]struct{},
	candidate contractEstablishment,
	validator ContractHistoryDocumentValidator,
) (contractEstablishment, error) {
	eventRaw, err := reader.readBlob(ctx, contractGitTreeEntry{
		Mode: candidate.EventMode, Kind: "blob", OID: candidate.EventOID, Path: candidate.EventPath,
	}, contract.MaxFileBytes)
	if err != nil {
		return contractEstablishment{}, err
	}
	var event contractHistoricalEvent
	if err := yaml.Unmarshal(eventRaw, &event); err != nil || event.Subject != contractID || event.Version != requestedVersion || event.Transition != "publish" {
		return contractEstablishment{}, fmt.Errorf("%w: publish event identity mismatch", ErrContractHistoryInvalid)
	}
	parts := strings.Split(candidate.EventPath, "/")
	owner := parts[0]
	parsedID, parseErr := artifact.ParseID(contractID)
	if parseErr != nil || event.Actor.System != owner || strings.TrimSuffix(path.Base(candidate.EventPath), ".yaml") != event.Event {
		return contractEstablishment{}, fmt.Errorf("%w: publish event %q has mismatched owner, actor, or event id", ErrContractHistoryInvalid, candidate.EventPath)
	}
	// The event lives in its actor's section. The contract id may have been minted
	// under another system only when the actor owns that system's section at the
	// anchor: a renamed participant publishing a contract it wrote under its old id.
	// The answer is the manifest's (ownedPreviousIDsAt, the one accessor); a
	// manifest that cannot be read is an error, not "owns nothing".
	if owner != parsedID.System {
		owned, err := ownedPreviousIDsAt(ctx, repoDir, anchor, owner)
		if err != nil {
			return contractEstablishment{}, fmt.Errorf("%w: cannot read the space manifest at %s to check that %s owns the %s section: %w", ErrContractHistoryInvalid, anchor, owner, parsedID.System, err)
		}
		if !slices.Contains(owned, parsedID.System) {
			return contractEstablishment{}, fmt.Errorf("%w: publish event %q has mismatched owner, actor, or event id", ErrContractHistoryInvalid, candidate.EventPath)
		}
		candidate.ActorOwnedIDs = owned
	}
	profile, issues := contract.ResolveDigestProfile(event.Schema, event.DigestProfile)
	if len(issues) != 0 {
		return contractEstablishment{}, fmt.Errorf("%w: publish event %q has invalid profile: %v", ErrContractHistoryInvalid, candidate.EventPath, issues)
	}
	if event.Schema == "event/v2" {
		if issues := contract.ValidatePublicationIntent(event.Publication); len(issues) != 0 {
			return contractEstablishment{}, fmt.Errorf("%w: publish event %q has invalid publication identity: %v", ErrContractHistoryInvalid, candidate.EventPath, issues)
		}
	}
	if _, changed := descriptorHistory[candidate.CommitSHA]; !changed {
		return contractEstablishment{}, fmt.Errorf("%w: matching event does not change descriptor", ErrContractHistoryInvalid)
	}
	treeObjectID, currentFile, err := readHistoricalContractRoot(ctx, repoDir, reader, candidate.CommitSHA, descriptorPath)
	if err != nil {
		return contractEstablishment{}, err
	}
	current, err := parseHistoricalDescriptor(currentFile.Raw)
	if err != nil || current.ID != contractID || current.Version != requestedVersion {
		return contractEstablishment{}, fmt.Errorf("%w: descriptor identity mismatch", ErrContractHistoryInvalid)
	}
	if parent := candidate.Parent; parent != "" {
		parentFile, parentErr := reader.readPath(ctx, parent, descriptorPath, contract.MaxFileBytes)
		if parentErr == nil {
			prior, parseErr := parseHistoricalDescriptor(parentFile.Raw)
			if parseErr != nil || prior.Version == requestedVersion {
				return contractEstablishment{}, fmt.Errorf("%w: invalid prior descriptor", ErrContractHistoryInvalid)
			}
		} else if !errors.Is(parentErr, ErrContractHistoryInvalid) {
			return contractEstablishment{}, parentErr
		}
	}
	if err := validateContractPublicationPair(current, event, profile); err != nil {
		return contractEstablishment{}, err
	}
	if err := validator.ValidateHistoricalContractDocuments(ctx, ContractHistoryDocuments{
		Descriptor: ContractHistoryDocument{Path: descriptorPath, Schema: current.Schema, Raw: currentFile.Raw},
		PublishEvent: ContractHistoryDocument{
			Path: candidate.EventPath, Schema: event.Schema, Raw: eventRaw,
		},
	}); err != nil {
		return contractEstablishment{}, fmt.Errorf("%w: canonical document validation failed: %w", ErrContractHistoryInvalid, err)
	}
	candidate.Descriptor = current
	candidate.EventRaw = eventRaw
	candidate.TreeObjectID = treeObjectID
	candidate.DescriptorFile = currentFile
	candidate.Event = event
	candidate.Profile = profile
	return candidate, nil
}

// readHistoricalContractRoot answers two questions about commit: what does the
// contract descriptor hold, and which tree object is the contract root. The
// descriptor is read first because a root without one is the more specific
// refusal. Two ls-trees are unavoidable: git lists a path's tree entry only
// when no deeper path is requested in the same call (asking for the root and
// the descriptor together returns the descriptor alone).
func readHistoricalContractRoot(ctx context.Context, repoDir string, reader *contractGitBatchReader, commit, descriptorPath string) (string, ContractSnapshotFile, error) {
	contractRoot := path.Dir(descriptorPath)
	file, err := reader.readPath(ctx, commit, descriptorPath, contract.MaxFileBytes)
	if err != nil {
		return "", ContractSnapshotFile{}, err
	}
	entries, err := contractGitListTree(ctx, repoDir, commit, false, contractRoot)
	if err != nil {
		return "", ContractSnapshotFile{}, err
	}
	if len(entries) != 1 || entries[0].Path != contractRoot || entries[0].Kind != "tree" || entries[0].Mode != "040000" {
		return "", ContractSnapshotFile{}, fmt.Errorf("%w: contract root %q is not a Git tree", ErrContractHistoryInvalid, contractRoot)
	}
	return entries[0].OID, file, nil
}

// releaseHistoricalResolution invalidates the borrowed raw-byte views shared
// by a visitor and the resolver. Metadata remains readable, but no batch call
// can accidentally keep every historical package live after callbacks return.
func releaseHistoricalResolution(result *HistoricalResolution) {
	if result == nil {
		return
	}
	result.Snapshot.PublishEventRaw = nil
	for index := range result.Snapshot.Files {
		result.Snapshot.Files[index].Raw = nil
	}
	for name := range result.Snapshot.CarriedSet.Bytes {
		delete(result.Snapshot.CarriedSet.Bytes, name)
	}
}

func resolveContractVersionAt(ctx context.Context, repoDir, anchor, contractID, requestedVersion string, validator ContractHistoryDocumentValidator) (HistoricalSnapshot, error) {
	parsedID, err := artifact.ParseID(contractID)
	canonical, versionErr := version.Canonical(requestedVersion)
	if err != nil || parsedID.Prefix != "XC" || parsedID.Class != artifact.ClassStanding ||
		versionErr != nil || canonical != requestedVersion || !validRemoteRecoveryOID(anchor) || validator == nil {
		return HistoricalSnapshot{}, ErrContractInvalidReference
	}
	var owned HistoricalSnapshot
	err = visitContractVersionsAt(ctx, repoDir, anchor, contractID, []string{requestedVersion}, validator, func(result *HistoricalResolution) error {
		if result.Err != nil {
			return result.Err
		}
		owned = cloneHistoricalSnapshot(result.Snapshot)
		return nil
	})
	return owned, err
}

func bytesClone(raw []byte) []byte { return append([]byte(nil), raw...) }

func cloneHistoricalSnapshot(snapshot HistoricalSnapshot) HistoricalSnapshot {
	clone := snapshot
	clone.PublishEventRaw = bytesClone(snapshot.PublishEventRaw)
	clone.Files = make([]ContractSnapshotFile, len(snapshot.Files))
	for index, file := range snapshot.Files {
		clone.Files[index] = cloneContractSnapshotFile(file)
	}
	clone.Descriptor = cloneContractDescriptor(snapshot.Descriptor)
	clone.CarriedSet = snapshot.CarriedSet
	clone.CarriedSet.Descriptor = cloneContractDescriptor(snapshot.CarriedSet.Descriptor)
	clone.CarriedSet.Entries = append([]contract.Entry(nil), snapshot.CarriedSet.Entries...)
	clone.CarriedSet.PerFileDigest = make(map[string]string, len(snapshot.CarriedSet.PerFileDigest))
	for name, digest := range snapshot.CarriedSet.PerFileDigest {
		clone.CarriedSet.PerFileDigest[name] = digest
	}
	clone.CarriedSet.Bytes = make(map[string][]byte, len(snapshot.CarriedSet.Bytes))
	for name, raw := range snapshot.CarriedSet.Bytes {
		clone.CarriedSet.Bytes[name] = bytesClone(raw)
	}
	return clone
}

func cloneContractDescriptor(descriptor contract.Descriptor) contract.Descriptor {
	clone := descriptor
	clone.Artifacts = append([]contract.Entry(nil), descriptor.Artifacts...)
	if descriptor.GeneratedFrom != nil {
		generated := *descriptor.GeneratedFrom
		clone.GeneratedFrom = &generated
	}
	return clone
}

func publishedBefore(history []HistoricalSnapshot, index int) []contract.PublishedContract {
	out := make([]contract.PublishedContract, 0, index)
	for _, snapshot := range history[:index] {
		out = append(out, historicalPublishedContract(snapshot))
	}
	return out
}

func historicalPublishedContract(snapshot HistoricalSnapshot) contract.PublishedContract {
	modes := make(map[string]string, len(snapshot.Files))
	for _, file := range snapshot.Files {
		modes[file.Path] = file.Mode
	}
	return contract.PublishedContract{
		Version: snapshot.Version, DescriptorRaw: append([]byte(nil), snapshot.file(contract.DescriptorPath).Raw...),
		Set: snapshot.CarriedSet, Modes: modes,
	}
}

// selectPublicationMutationBaseline returns the publication whose tree main
// actually carries: the LAST-ESTABLISHED one. publicationHistoryAt walks
// `git log --first-parent --reverse`, so history is ordered oldest first and
// the final entry is the most recent publication — whatever it wrote is what
// a new publication is about to overwrite.
//
// It used to prefer the snapshot matching the candidate's current version and
// otherwise the semver-highest. Both are the same answer while every
// publication is on the newest line, and both are wrong the moment one is not:
// see the derivation in PlanPublication, and live run 2026-08-05, where
// publishing 1.2.0 after 2.0.0 could not produce a write the funnel would
// accept. The precondition is about bytes, not about semver order.
func selectPublicationMutationBaseline(history []HistoricalSnapshot) *HistoricalSnapshot {
	if len(history) == 0 {
		return nil
	}
	selected := history[len(history)-1]
	return &selected
}

var _ ContractPublicationMain = (*ContractPublicationRepository)(nil)
var _ ContractPublicationPlanningReader = (*ContractPublicationRepository)(nil)
