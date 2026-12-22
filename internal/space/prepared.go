package space

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ydnikolaev/a2ahub/internal/contract"
	"github.com/ydnikolaev/a2ahub/internal/host"
	"github.com/ydnikolaev/a2ahub/internal/operation"
	"github.com/ydnikolaev/a2ahub/internal/version"
)

const preparedVersion = 1

var (
	// ErrPreparedInvalid is part of the public package API.
	ErrPreparedInvalid = errors.New("space: prepared submission is invalid")
	// ErrPreparedDigestMismatch is part of the public package API.
	ErrPreparedDigestMismatch = errors.New("space: prepared submission digest mismatch")
	// ErrPreparedTargetStale is part of the public package API.
	ErrPreparedTargetStale = errors.New("space: prepared-target-stale")
	// ErrPreparedFloorStale is part of the public package API.
	ErrPreparedFloorStale = errors.New("space: prepared-floor-stale")
	// ErrPreparedProducerConflict is part of the public package API.
	ErrPreparedProducerConflict = errors.New("space: caller supplied produced_by before preparation")
)

// CandidateSubmitValidator is the optional pre-stamp candidate/evaluator
// check. SubmitValidator remains the mandatory final-byte validation seam.
// CandidateSubmitValidator is part of the public package API.
type CandidateSubmitValidator interface {
	ValidateSubmitCandidate(ctx context.Context, files []FileWrite) error
}

// PreparationContext binds mutable environment facts before any external
// side effect. ProducerCompatibility defaults to the funnel binary version.
// PreparationContext is part of the public package API.
type PreparationContext struct {
	TargetIdentity string
	// BaseCommitSHA is the authoritative commit at BaseBranch that a
	// recoverable submission was prepared against. It is required whenever
	// Recovery is requested so a remote retry cannot accept an otherwise
	// matching commit built atop a different base tree.
	BaseCommitSHA         string
	ObservedSpaceFloor    string
	FeatureFloor          string
	SchemaFloor           string
	ProfileFloor          string
	ProducerCompatibility string
	Recovery              *RecoveryV1
}

// SubmissionRuntime contains only invocation-local facts that cannot be
// journaled: the local mirror, push endpoint, refreshed credential, current
// bound target/floor, and the last prior result to preserve on a refusal.
// SubmissionRuntime is part of the public package API.
type SubmissionRuntime struct {
	RepoDir           string
	RemoteURL         string
	Credential        host.Credential
	TargetIdentity    string
	CurrentSpaceFloor string
	PriorResult       WriteResult
	// Phases is the recorder the resulting write reports its stages to; see
	// SubmitRequest.Phases. Nil means none.
	Phases PhaseRecorder
}

// PreparedHostRequest is the frozen non-secret host request projection.
type PreparedHostRequest struct {
	Repository               host.Repo
	HeadBranch               string
	BaseBranch               string
	PRTitle                  string
	PRBody                   string
	AllowForkFallback        bool
	AllowSpaceInfrastructure bool
	ReplaceOrphanBranch      bool
}

// PreparedSubmission is an immutable value object to callers: every field is
// private and every slice-returning accessor clones. Its journal codec lives
// in prepared_journal.go and refuses delete-bearing values.
// PreparedSubmission is part of the public package API.
type PreparedSubmission struct {
	data preparedSubmissionData
}

type preparedSubmissionData struct {
	version                  int
	targetIdentity           string
	observedSpaceFloor       string
	featureFloor             string
	schemaFloor              string
	profileFloor             string
	producerCompatibility    string
	remoteIdentityDigest     string
	system                   string
	verb                     string
	artifactID               string
	artifactIDs              []string
	operationKey             string
	mutations                []Mutation
	commitMessageBase        string
	commitMessage            string
	commitAuthorName         string
	commitAuthorEmail        string
	repository               host.Repo
	headBranch               string
	baseBranch               string
	baseCommitSHA            string
	prTitle                  string
	prBody                   string
	allowForkFallback        bool
	allowSpaceInfrastructure bool
	replaceOrphanBranch      bool
	writerPreviousIDs        []string
	preparedDigest           string
	recoveryJSON             []byte
	recoveryDigest           string
}

type preparedDigestPayload struct {
	Version                  int                    `json:"version"`
	TargetIdentity           string                 `json:"target_identity"`
	ObservedSpaceFloor       string                 `json:"observed_space_floor"`
	FeatureFloor             string                 `json:"feature_floor"`
	SchemaFloor              string                 `json:"schema_floor"`
	ProfileFloor             string                 `json:"profile_floor"`
	ProducerCompatibility    string                 `json:"producer_compatibility"`
	RemoteIdentityDigest     string                 `json:"remote_identity_digest"`
	System                   string                 `json:"system"`
	Verb                     string                 `json:"verb"`
	ArtifactID               string                 `json:"artifact_id"`
	ArtifactIDs              []string               `json:"artifact_ids"`
	OperationKey             string                 `json:"operation_key"`
	Mutations                []preparedMutationWire `json:"mutations"`
	CommitMessageBase        string                 `json:"commit_message_base"`
	CommitAuthorName         string                 `json:"commit_author_name"`
	CommitAuthorEmail        string                 `json:"commit_author_email"`
	Repository               string                 `json:"repository"`
	HeadBranch               string                 `json:"head_branch"`
	BaseBranch               string                 `json:"base_branch"`
	BaseCommitSHA            string                 `json:"base_commit_sha"`
	PRTitle                  string                 `json:"pr_title"`
	PRBody                   string                 `json:"pr_body"`
	AllowForkFallback        bool                   `json:"allow_fork_fallback"`
	AllowSpaceInfrastructure bool                   `json:"allow_space_infrastructure"`
	ReplaceOrphanBranch      bool                   `json:"replace_orphan_branch"`
	// WriterPreviousIDs is omitted when empty so every prepared digest and
	// journal written before the field existed stays byte-identical.
	WriterPreviousIDs []string `json:"writer_previous_ids,omitempty"`
}

// Submit preserves the compatibility one-shot API while routing through the
// same immutable preparation boundary used by restartable callers.
// Submit is part of the public package API.
func (f *WriteFunnel) Submit(ctx context.Context, request SubmitRequest) (WriteResult, error) {
	target := repositoryIdentity(request.Repo)
	prepared, err := f.PrepareSubmission(ctx, request, PreparationContext{
		TargetIdentity: target, ObservedSpaceFloor: request.MinBinaryVersion,
		ProducerCompatibility: f.binaryVersion,
	})
	if err != nil {
		return baseWriteResult("", request.ArtifactIDs), err
	}
	return f.SubmitPrepared(ctx, prepared, SubmissionRuntime{
		RepoDir: request.RepoDir, RemoteURL: request.RemoteURL, Credential: request.Credential,
		TargetIdentity: target, CurrentSpaceFloor: request.MinBinaryVersion,
		Phases: request.Phases,
	})
}

// boundedPRTitle cuts a title that lists many ids to what GitHub accepts and a
// recovery record holds; the commit message keeps the whole list.
func boundedPRTitle(title string) string {
	runes := []rune(title)
	if len(runes) <= recoveryMaxPRTitleRunes {
		return title
	}
	return string(runes[:recoveryMaxPRTitleRunes-3]) + "..."
}

// PrepareSubmission validates, stamps, revalidates and freezes one exact
// submission without branch/commit/push/PR or any other external write.
// PrepareSubmission is part of the public package API.
func (f *WriteFunnel) PrepareSubmission(ctx context.Context, candidate SubmitRequest, preparation PreparationContext) (PreparedSubmission, error) {
	const op = "PrepareSubmission"
	mutations, err := normalizeMutations(candidate.Files, candidate.Mutations)
	if err != nil {
		return PreparedSubmission{}, &Error{Op: op, Err: err}
	}
	candidate.WriterPreviousIDs, err = resolveWriterPreviousIDs(ctx, candidate, preparation, mutations)
	if err != nil {
		return PreparedSubmission{}, &Error{Op: op, Input: candidate.ArtifactID, Err: err}
	}
	branchID, err := validatePreparedRequest(candidate, preparation, mutations)
	if err != nil {
		return PreparedSubmission{}, &Error{Op: op, Input: candidate.ArtifactID, Err: err}
	}
	if err := f.validateMutationSet(candidate.OperationKey, mutations); err != nil {
		return PreparedSubmission{}, &Error{Op: op, Err: err}
	}
	if preparation.ProducerCompatibility == "" {
		preparation.ProducerCompatibility = f.binaryVersion
	}
	if preparation.ObservedSpaceFloor == "" {
		preparation.ObservedSpaceFloor = candidate.MinBinaryVersion
	}
	if err := validatePreparationFloors(f.binaryVersion, preparation); err != nil {
		return PreparedSubmission{}, &Error{Op: op, Err: err}
	}
	if preparation.Recovery != nil && !validRemoteRecoveryOID(preparation.BaseCommitSHA) {
		return PreparedSubmission{}, &Error{Op: op, Err: ErrPreparedInvalid}
	}

	phases := phasesOf(candidate.Phases)
	phases.Mark("prepare-checks")
	writeFiles := mutationWrites(mutations)
	if f.validator == nil && f.finalValidationRequired() {
		return PreparedSubmission{}, &Error{Op: op, Err: ErrSubmitValidatorRequired}
	}
	if validator, ok := f.validator.(CandidateSubmitValidator); ok {
		if err := validator.ValidateSubmitCandidate(ctx, cloneFiles(writeFiles)); err != nil {
			return PreparedSubmission{}, &Error{Op: op, Err: err}
		}
	}
	for _, file := range writeFiles {
		if strings.Contains(file.Path, eventPathMarker) && hasProducerStamp(file.Content) {
			return PreparedSubmission{}, &Error{Op: op, Input: file.Path, Err: ErrPreparedProducerConflict}
		}
	}
	phases.Mark("validate-candidate")
	stamped, err := StampProducer(writeFiles, f.binaryVersion, preparation.ObservedSpaceFloor)
	if err != nil {
		return PreparedSubmission{}, &Error{Op: op, Err: err}
	}
	applyStampedWrites(mutations, stamped)
	phases.Mark("stamp")
	finalFiles := mutationWrites(mutations)
	if f.validator != nil {
		if err := f.validator.ValidateSubmit(ctx, cloneFiles(finalFiles)); err != nil {
			return PreparedSubmission{}, &Error{Op: op, Err: err}
		}
	}
	phases.Mark("validate-final")

	branch := BranchName(candidate.System, candidate.Verb, branchID)
	baseBranch := resolvedBaseBranch(candidate)
	artifactIDs := append([]string(nil), candidate.ArtifactIDs...)
	if candidate.OperationKey != "" && len(artifactIDs) == 0 && candidate.ArtifactID != "" {
		artifactIDs = []string{candidate.ArtifactID}
	}
	prBody := candidate.PRBody
	if candidate.OperationKey != "" {
		prBody = appendOperationMetadata(prBody, candidate.OperationKey, artifactIDs)
	}
	approvedGates, _ := contract.CanonicalApprovedGates(candidate.ApprovedGates)
	messageBase := withApprovedGatesTrailer(withBuildNote(candidate.CommitMessage, candidate.ArtifactID, f.build), candidate.ArtifactID, approvedGates)
	data := preparedSubmissionData{
		version: preparedVersion, targetIdentity: preparation.TargetIdentity,
		observedSpaceFloor: preparation.ObservedSpaceFloor, featureFloor: preparation.FeatureFloor,
		schemaFloor: preparation.SchemaFloor, profileFloor: preparation.ProfileFloor,
		producerCompatibility: preparation.ProducerCompatibility,
		system:                candidate.System, verb: candidate.Verb, artifactID: candidate.ArtifactID,
		artifactIDs: artifactIDs, operationKey: candidate.OperationKey,
		mutations: cloneMutations(mutations), commitMessageBase: messageBase,
		commitMessage: messageBase, commitAuthorName: candidate.CommitAuthorName,
		commitAuthorEmail: candidate.CommitAuthorEmail, repository: candidate.Repo,
		headBranch: branch, baseBranch: baseBranch, baseCommitSHA: preparation.BaseCommitSHA,
		prTitle: boundedPRTitle(candidate.PRTitle), prBody: prBody,
		allowForkFallback:        candidate.AllowForkFallback,
		allowSpaceInfrastructure: candidate.AllowSpaceInfrastructure,
		replaceOrphanBranch:      candidate.ReplaceOrphanBranch,
		writerPreviousIDs:        cloneWriterPreviousIDs(candidate.WriterPreviousIDs),
	}
	data.remoteIdentityDigest, err = canonicalRemoteIdentityDigest(candidate.RemoteURL, candidate.Repo)
	if err != nil {
		return PreparedSubmission{}, &Error{Op: op, Err: err}
	}
	data.preparedDigest, err = preparedDataDigest(data)
	if err != nil {
		return PreparedSubmission{}, &Error{Op: op, Err: err}
	}
	if preparation.Recovery != nil {
		record := *preparation.Recovery
		record.ArtifactIDs = append([]string(nil), data.artifactIDs...)
		slices.Sort(record.ArtifactIDs)
		record.BaseBranch = data.baseBranch
		record.Flags = RecoveryFlagsV1{
			AllowForkFallback: data.allowForkFallback, AllowSpaceInfrastructure: data.allowSpaceInfrastructure,
			ReplaceOrphanBranch: data.replaceOrphanBranch, WriterPreviousIDs: cloneWriterPreviousIDs(data.writerPreviousIDs),
		}
		record.HeadBranch, record.OperationKey = data.headBranch, data.operationKey
		record.PRBody, record.PRTitle = data.prBody, data.prTitle
		record.PreparedDigest = data.preparedDigest
		record.Repository, record.System = repositoryIdentity(data.repository), data.system
		record.Verb, record.Version = data.verb, recoveryVersion
		encoded, digest, rerr := EncodeRecoveryV1Trailer(record)
		if rerr != nil {
			return PreparedSubmission{}, &Error{Op: op, Err: rerr}
		}
		data.recoveryJSON, rerr = EncodeRecoveryV1(record)
		if rerr != nil {
			return PreparedSubmission{}, &Error{Op: op, Err: rerr}
		}
		data.recoveryDigest = digest
		data.commitMessage = appendRecoveryTrailers(data.commitMessageBase, record, encoded, digest)
	}
	prepared := PreparedSubmission{data: clonePreparedData(data)}
	if err := prepared.verify(); err != nil {
		return PreparedSubmission{}, &Error{Op: op, Err: err}
	}
	phases.Mark("freeze")
	return prepared, nil
}

// SubmitPrepared verifies every frozen layer and current target/floor before
// making a host or Git call. It refreshes only the runtime credential/path.
// SubmitPrepared is part of the public package API.
func (f *WriteFunnel) SubmitPrepared(ctx context.Context, prepared PreparedSubmission, runtime SubmissionRuntime) (WriteResult, error) {
	const op = "SubmitPrepared"
	prior := runtime.PriorResult
	if prior.Stage == "" {
		prior = baseWriteResult(prepared.data.headBranch, prepared.data.artifactIDs)
	}
	if err := prepared.verify(); err != nil {
		return prior, &Error{Op: op, Input: prepared.data.headBranch, Err: err}
	}
	if err := f.validateMutationSet(prepared.data.operationKey, prepared.data.mutations); err != nil {
		return prior, &Error{Op: op, Input: prepared.data.headBranch, Err: err}
	}
	if err := validatePreparedSemantics(prepared.data); err != nil {
		return prior, &Error{Op: op, Input: prepared.data.headBranch, Err: err}
	}
	if runtime.TargetIdentity == "" || runtime.TargetIdentity != prepared.data.targetIdentity {
		return prior, &Error{Op: op, Input: runtime.TargetIdentity, Err: ErrPreparedTargetStale}
	}
	if err := verifyPreparedFloor(runtime.CurrentSpaceFloor, prepared.data); err != nil {
		return prior, &Error{Op: op, Input: runtime.CurrentSpaceFloor, Err: err}
	}
	remoteDigest, err := canonicalRemoteIdentityDigest(runtime.RemoteURL, prepared.data.repository)
	if err != nil || remoteDigest != prepared.data.remoteIdentityDigest {
		return prior, &Error{Op: op, Input: runtime.TargetIdentity, Err: ErrPreparedTargetStale}
	}
	request := prepared.submitRequest(runtime)
	return f.submitPreparedRequest(ctx, request, prior, &prepared)
}

func (f *WriteFunnel) finalValidationRequired() bool {
	older, err := versionOlderThan(f.binaryVersion, version.OperationalConfidenceFloor)
	return err != nil || !older
}

// Digest is part of the public package API.
func (p PreparedSubmission) Digest() string { return p.data.preparedDigest }

// RecoveryDigest is part of the public package API.
func (p PreparedSubmission) RecoveryDigest() string { return p.data.recoveryDigest }

// Branch is part of the public package API.
func (p PreparedSubmission) Branch() string { return p.data.headBranch }

// OperationKey is part of the public package API.
func (p PreparedSubmission) OperationKey() string { return p.data.operationKey }

// ArtifactIDs is part of the public package API.
func (p PreparedSubmission) ArtifactIDs() []string {
	return append([]string(nil), p.data.artifactIDs...)
}

// Mutations is part of the public package API.
func (p PreparedSubmission) Mutations() []Mutation { return cloneMutations(p.data.mutations) }

// HostRequest is part of the public package API.
func (p PreparedSubmission) HostRequest() PreparedHostRequest {
	return PreparedHostRequest{
		Repository: p.data.repository, HeadBranch: p.data.headBranch, BaseBranch: p.data.baseBranch,
		PRTitle: p.data.prTitle, PRBody: p.data.prBody, AllowForkFallback: p.data.allowForkFallback,
		AllowSpaceInfrastructure: p.data.allowSpaceInfrastructure,
		ReplaceOrphanBranch:      p.data.replaceOrphanBranch,
	}
}

func (p PreparedSubmission) verify() error {
	if p.data.version != preparedVersion || p.data.preparedDigest == "" {
		return ErrPreparedInvalid
	}
	if p.data.remoteIdentityDigest != "" && !validTypedSHA256(p.data.remoteIdentityDigest) {
		return ErrPreparedInvalid
	}
	if err := validatePreparedSemantics(p.data); err != nil {
		return err
	}
	want, err := preparedDataDigest(p.data)
	if err != nil {
		return err
	}
	if p.data.preparedDigest != want {
		return ErrPreparedDigestMismatch
	}
	if p.data.recoveryDigest == "" && len(p.data.recoveryJSON) == 0 {
		if p.data.commitMessage != p.data.commitMessageBase {
			return ErrPreparedDigestMismatch
		}
		return nil
	}
	if p.data.recoveryDigest == "" || len(p.data.recoveryJSON) == 0 || RecoveryDigest(p.data.recoveryJSON) != p.data.recoveryDigest {
		return ErrRecoveryDigestMismatch
	}
	record, err := DecodeRecoveryV1(p.data.recoveryJSON)
	if err != nil {
		return err
	}
	if record.PreparedDigest != p.data.preparedDigest || record.HeadBranch != p.data.headBranch ||
		record.OperationKey != p.data.operationKey || record.BaseBranch != p.data.baseBranch ||
		record.Repository != repositoryIdentity(p.data.repository) || record.System != p.data.system ||
		record.Verb != p.data.verb || record.PRTitle != p.data.prTitle || record.PRBody != p.data.prBody ||
		!slices.Equal(record.ArtifactIDs, p.data.artifactIDs) ||
		!record.Flags.equal(RecoveryFlagsV1{
			AllowForkFallback:        p.data.allowForkFallback,
			AllowSpaceInfrastructure: p.data.allowSpaceInfrastructure,
			ReplaceOrphanBranch:      p.data.replaceOrphanBranch,
			WriterPreviousIDs:        cloneWriterPreviousIDs(p.data.writerPreviousIDs),
		}) {
		return ErrPreparedDigestMismatch
	}
	encoded, digest, err := EncodeRecoveryV1Trailer(record)
	if err != nil || digest != p.data.recoveryDigest ||
		p.data.commitMessage != appendRecoveryTrailers(p.data.commitMessageBase, record, encoded, digest) {
		return ErrPreparedDigestMismatch
	}
	return nil
}

func (p PreparedSubmission) submitRequest(runtime SubmissionRuntime) SubmitRequest {
	data := clonePreparedData(p.data)
	return SubmitRequest{
		RepoDir: runtime.RepoDir, System: data.system, Verb: data.verb, ArtifactID: data.artifactID,
		ArtifactIDs: data.artifactIDs, OperationKey: data.operationKey, Mutations: data.mutations,
		CommitMessage: data.commitMessage, CommitAuthorName: data.commitAuthorName,
		CommitAuthorEmail: data.commitAuthorEmail, RemoteURL: runtime.RemoteURL,
		Repo: data.repository, BaseBranch: data.baseBranch, ExpectedBaseSHA: data.baseCommitSHA,
		PRTitle: data.prTitle, PRBody: data.prBody,
		Credential: runtime.Credential, Phases: runtime.Phases, AllowForkFallback: data.allowForkFallback,
		ReplaceOrphanBranch:      data.replaceOrphanBranch,
		AllowSpaceInfrastructure: data.allowSpaceInfrastructure,
		WriterPreviousIDs:        data.writerPreviousIDs,
	}
}

func validatePreparedRequest(candidate SubmitRequest, preparation PreparationContext, mutations []Mutation) (string, error) {
	if candidate.Verb == "" {
		return "", ErrMissingVerb
	}
	branchID := candidate.ArtifactID
	if candidate.OperationKey != "" {
		if !operation.Valid(candidate.OperationKey) {
			return "", ErrInvalidOperationKey
		}
		branchID = candidate.OperationKey
	}
	if err := validateBranchSegments(candidate.System, candidate.Verb, branchID); err != nil {
		return "", err
	}
	if preparation.TargetIdentity == "" || preparation.TargetIdentity != repositoryIdentity(candidate.Repo) ||
		!validRecoveryRepository(preparation.TargetIdentity) {
		return "", ErrPreparedTargetStale
	}
	if candidate.MinBinaryVersion != "" && preparation.ObservedSpaceFloor != "" &&
		candidate.MinBinaryVersion != preparation.ObservedSpaceFloor {
		return "", fmt.Errorf("%w: this write was prepared against space floor %s and the space now declares %s; re-run the command to prepare against the current floor",
			ErrPreparedFloorStale, preparation.ObservedSpaceFloor, candidate.MinBinaryVersion)
	}
	// WriterPreviousIDs here are the journalled ones, checked for shape only: they
	// are not re-read against the manifest at the tip. A journal that outlived a
	// manifest change is caught by V3 on the land (which maps every path to its
	// owner from the manifest at the merge), so no tip re-check is made here.
	if err := ValidateWriterPreviousIDs(candidate.System, candidate.WriterPreviousIDs); err != nil {
		return "", fmt.Errorf("%w: %w", ErrPreparedInvalid, err)
	}
	for _, mutation := range mutations {
		if !sectionOK(candidate.System, candidate.WriterPreviousIDs, mutation.Path) &&
			(!candidate.AllowSpaceInfrastructure || !spaceInfraOK(mutation.Path)) {
			return "", fmt.Errorf("%w: %s", ErrWrongSection, mutation.Path)
		}
	}
	if _, ok := contract.CanonicalApprovedGates(candidate.ApprovedGates); !ok {
		return "", fmt.Errorf("%w: approved gates %q are not all approvable gates (G1-G4)", ErrPreparedInvalid, candidate.ApprovedGates)
	}
	for _, line := range strings.Split(candidate.CommitMessage, "\n") {
		trimmed := strings.TrimSpace(line)
		for _, name := range []string{
			"A2A-Operation-Key:", "A2A-Plan-Digest:", "A2A-Target:",
			"A2A-Prepared-Digest:", "A2A-Recovery-Version:",
			"A2A-Recovery-Digest:", "A2A-Recovery-v1:",
			approvedGatesTrailerName + ":", builtByTrailerName + ":",
		} {
			if strings.HasPrefix(trimmed, name) {
				return "", fmt.Errorf("%w: caller supplied reserved trailer %s", ErrPreparedInvalid, name)
			}
		}
	}
	if candidate.OperationKey != "" && strings.Contains(candidate.PRBody, operationMetadataPrefix) {
		return "", fmt.Errorf("%w: caller supplied reserved PR operation metadata", ErrPreparedInvalid)
	}
	return branchID, nil
}

func validatePreparationFloors(binaryVersion string, preparation PreparationContext) error {
	for name, floor := range map[string]string{
		"the space's own min_binary_version": preparation.ObservedSpaceFloor,
		"a feature floor":                    preparation.FeatureFloor,
		"a schema floor":                     preparation.SchemaFloor,
		"a publication-profile floor":        preparation.ProfileFloor,
		"a producer-compatibility floor":     preparation.ProducerCompatibility,
	} {
		if floor == "" {
			continue
		}
		canonical, err := version.Canonical(floor)
		if err != nil || canonical != floor {
			// The remedy is named here rather than in a separate
			// binary-version guard, because a DEVELOPMENT BUILD reaches this
			// loop through the producer-compatibility floor — observed, not
			// assumed: `go build ./cmd/a2a` stamps "dev", that string becomes
			// the producer compatibility, and this branch fires first. A
			// separate guard on binaryVersion would be unreachable in the case
			// it was written for, which is the defect this epic is about.
			hint := ""
			if version.IsDevBuild(floor) {
				hint = "; this is a DEVELOPMENT BUILD — stamp it to write from source: go build -ldflags \"-X main.version=<version>\" ./cmd/a2a"
			}
			return fmt.Errorf("%w: %s is %q, which is not a canonical MAJOR.MINOR.PATCH version, so a floor comparison against it cannot be trusted and the write is refused rather than guessed%s",
				ErrPreparedFloorStale, name, floor, hint)
		}
	}
	if preparation.ObservedSpaceFloor != "" {
		older, err := versionOlderThan(binaryVersion, preparation.ObservedSpaceFloor)
		if err != nil {
			return err
		}
		if older {
			return fmt.Errorf("%w: current binary %s; space requires min_binary_version %s; update a2a before retrying the write", ErrStaleBinaryVersion, binaryVersion, preparation.ObservedSpaceFloor)
		}
	}
	data := preparedSubmissionData{
		featureFloor: preparation.FeatureFloor, schemaFloor: preparation.SchemaFloor,
		profileFloor: preparation.ProfileFloor, producerCompatibility: preparation.ProducerCompatibility,
	}
	return verifyPreparedFloor(preparation.ObservedSpaceFloor, data)
}

func verifyPreparedFloor(current string, data preparedSubmissionData) error {
	if current == "" {
		if data.observedSpaceFloor == "" && data.featureFloor == "" && data.schemaFloor == "" && data.profileFloor == "" {
			return nil
		}
		return fmt.Errorf("%w: the prepared write records floors (space %q, feature %q, schema %q, profile %q) but observed no current floor to compare them against; the space manifest was unreadable when this ran",
			ErrPreparedFloorStale, data.observedSpaceFloor, data.featureFloor, data.schemaFloor, data.profileFloor)
	}
	canonical, err := version.Canonical(current)
	if err != nil || canonical != current {
		return fmt.Errorf("%w: the current floor is %q, which is not a canonical MAJOR.MINOR.PATCH version", ErrPreparedFloorStale, current)
	}
	for name, required := range map[string]string{
		"feature": data.featureFloor, "schema": data.schemaFloor, "publication-profile": data.profileFloor,
	} {
		if required == "" {
			continue
		}
		older, err := versionOlderThan(current, required)
		if err != nil {
			return fmt.Errorf("%w: the %s floor %q cannot be compared against the current floor %q", ErrPreparedFloorStale, name, required, current)
		}
		if older {
			return fmt.Errorf("%w: this write needs %s floor %s and the space is at %s; raise the space's min_binary_version before writing",
				ErrPreparedFloorStale, name, required, current)
		}
	}
	if data.producerCompatibility != "" {
		compatibilityOlder, err := versionOlderThan(data.producerCompatibility, current)
		if err != nil {
			return fmt.Errorf("%w: the producer-compatibility floor %q cannot be compared against the current floor %q", ErrPreparedFloorStale, data.producerCompatibility, current)
		}
		if compatibilityOlder {
			return fmt.Errorf("%w: the producer declares compatibility %s, which is older than the space's floor %s",
				ErrPreparedFloorStale, data.producerCompatibility, current)
		}
	}
	return nil
}

func preparedDataDigest(data preparedSubmissionData) (string, error) {
	payload := preparedDigestPayload{
		Version: data.version, TargetIdentity: data.targetIdentity, ObservedSpaceFloor: data.observedSpaceFloor,
		FeatureFloor: data.featureFloor, SchemaFloor: data.schemaFloor, ProfileFloor: data.profileFloor,
		ProducerCompatibility: data.producerCompatibility, System: data.system, Verb: data.verb,
		RemoteIdentityDigest: data.remoteIdentityDigest,
		ArtifactID:           data.artifactID, ArtifactIDs: append([]string(nil), data.artifactIDs...),
		OperationKey: data.operationKey, Mutations: mutationsToWire(data.mutations),
		CommitMessageBase: data.commitMessageBase, CommitAuthorName: data.commitAuthorName,
		CommitAuthorEmail: data.commitAuthorEmail, Repository: repositoryIdentity(data.repository),
		HeadBranch: data.headBranch, BaseBranch: data.baseBranch, BaseCommitSHA: data.baseCommitSHA,
		PRTitle: data.prTitle, PRBody: data.prBody,
		AllowForkFallback: data.allowForkFallback, AllowSpaceInfrastructure: data.allowSpaceInfrastructure,
		ReplaceOrphanBranch: data.replaceOrphanBranch, WriterPreviousIDs: cloneWriterPreviousIDs(data.writerPreviousIDs),
	}
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(payload); err != nil {
		return "", fmt.Errorf("%w: digest encoding: %w", ErrPreparedInvalid, err)
	}
	digest := sha256.Sum256(bytes.TrimSuffix(encoded.Bytes(), []byte("\n")))
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

func clonePreparedData(data preparedSubmissionData) preparedSubmissionData {
	data.artifactIDs = append([]string(nil), data.artifactIDs...)
	data.mutations = cloneMutations(data.mutations)
	data.recoveryJSON = append([]byte(nil), data.recoveryJSON...)
	data.writerPreviousIDs = cloneWriterPreviousIDs(data.writerPreviousIDs)
	return data
}

// cloneWriterPreviousIDs copies the list and reads an empty one as nil, so the
// absent field and an empty one are the same value to the digest and the journal.
func cloneWriterPreviousIDs(ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	return append([]string(nil), ids...)
}

func cloneMutations(mutations []Mutation) []Mutation {
	out := make([]Mutation, len(mutations))
	for i := range mutations {
		out[i] = cloneMutation(mutations[i])
	}
	return out
}

func cloneFiles(files []FileWrite) []FileWrite {
	out := make([]FileWrite, len(files))
	for i := range files {
		out[i] = FileWrite{Path: files[i].Path, Content: bytes.Clone(files[i].Content)}
	}
	return out
}

func mutationWrites(mutations []Mutation) []FileWrite {
	files := make([]FileWrite, 0, len(mutations))
	for _, mutation := range mutations {
		if mutation.Operation == MutationWrite {
			files = append(files, FileWrite{Path: mutation.Path, Content: bytes.Clone(mutation.Bytes)})
		}
	}
	return files
}

func applyStampedWrites(mutations []Mutation, stamped []FileWrite) {
	byPath := make(map[string][]byte, len(stamped))
	for _, file := range stamped {
		byPath[file.Path] = file.Content
	}
	for i := range mutations {
		if mutations[i].Operation == MutationWrite {
			// bytes.Clone keeps an empty file empty; append onto nil would make it
			// nil, which the mutation validator refuses as a malformed write.
			mutations[i].Bytes = bytes.Clone(byPath[mutations[i].Path])
		}
	}
}

func repositoryIdentity(repository host.Repo) string { return repository.Owner + "/" + repository.Name }

func validatePreparedSemantics(data preparedSubmissionData) error {
	// The frozen message base carries the funnel's own approval trailer, which
	// the reservation in validatePreparedRequest refuses in CALLER text. Judge
	// the caller's part of the message: peel the trailer the funnel added, and
	// anything that still names it (a forged or malformed line) is refused.
	callerMessage := data.commitMessageBase
	if body, _, ok := splitApprovedGatesTrailer(callerMessage); ok {
		callerMessage = body
	}
	// The build note sits above the approval paragraph (T4); a journal
	// prepared before it existed has none and peels nothing.
	if body, _, ok := splitBuildNote(callerMessage); ok {
		callerMessage = body
	}
	candidate := SubmitRequest{
		System: data.system, Verb: data.verb, ArtifactID: data.artifactID,
		ArtifactIDs: append([]string(nil), data.artifactIDs...), OperationKey: data.operationKey,
		Mutations: cloneMutations(data.mutations), CommitMessage: callerMessage,
		CommitAuthorName: data.commitAuthorName, CommitAuthorEmail: data.commitAuthorEmail,
		Repo: data.repository, BaseBranch: data.baseBranch, PRTitle: data.prTitle,
		MinBinaryVersion: data.observedSpaceFloor, AllowForkFallback: data.allowForkFallback,
		AllowSpaceInfrastructure: data.allowSpaceInfrastructure, ReplaceOrphanBranch: data.replaceOrphanBranch,
		WriterPreviousIDs: cloneWriterPreviousIDs(data.writerPreviousIDs),
	}
	branchID, err := validatePreparedRequest(candidate, PreparationContext{
		TargetIdentity: data.targetIdentity, ObservedSpaceFloor: data.observedSpaceFloor,
		FeatureFloor: data.featureFloor, SchemaFloor: data.schemaFloor, ProfileFloor: data.profileFloor,
		ProducerCompatibility: data.producerCompatibility,
	}, candidate.Mutations)
	if err != nil {
		return err
	}
	if data.headBranch != BranchName(data.system, data.verb, branchID) ||
		data.baseBranch != resolvedBaseBranch(candidate) || !validRecoveryBranch(data.baseBranch) {
		return ErrPreparedInvalid
	}
	if err := validatePreparationFloors(data.producerCompatibility, PreparationContext{
		ObservedSpaceFloor: data.observedSpaceFloor, FeatureFloor: data.featureFloor,
		SchemaFloor: data.schemaFloor, ProfileFloor: data.profileFloor,
		ProducerCompatibility: data.producerCompatibility,
	}); err != nil {
		return err
	}
	if data.operationKey != "" {
		key, ids, ok := ParseOperationMetadata(data.prBody)
		if !ok || key != data.operationKey || !slices.Equal(ids, data.artifactIDs) {
			return ErrPreparedInvalid
		}
	}
	if len(data.recoveryJSON) > 0 && !validRemoteRecoveryOID(data.baseCommitSHA) {
		return ErrPreparedInvalid
	}
	return nil
}

func canonicalRemoteIdentityDigest(raw string, repository host.Repo) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	identity := ""
	if scp, ok := strings.CutPrefix(trimmed, "git@github.com:"); ok {
		identity = "github.com/" + strings.TrimSuffix(scp, ".git")
	} else {
		parsed, err := url.Parse(trimmed)
		if err != nil {
			return "", ErrPreparedTargetStale
		}
		switch {
		case parsed.Scheme == "":
			absolute, err := filepath.Abs(trimmed)
			if err != nil {
				return "", ErrPreparedTargetStale
			}
			identity = "file:" + filepath.Clean(absolute)
		case parsed.Scheme == "file":
			if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
				return "", ErrPreparedTargetStale
			}
			absolute, err := filepath.Abs(parsed.Path)
			if err != nil {
				return "", ErrPreparedTargetStale
			}
			identity = "file:" + filepath.Clean(absolute)
		case strings.EqualFold(parsed.Hostname(), "github.com"):
			if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
				return "", ErrPreparedTargetStale
			}
			identity = "github.com/" + strings.TrimSuffix(strings.TrimPrefix(parsed.Path, "/"), ".git")
		default:
			return "", ErrPreparedTargetStale
		}
	}
	want := strings.ToLower(repositoryIdentity(repository))
	if strings.HasPrefix(strings.ToLower(identity), "github.com/") &&
		strings.TrimPrefix(strings.ToLower(identity), "github.com/") != want {
		return "", ErrPreparedTargetStale
	}
	digest := sha256.Sum256([]byte(identity))
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

func appendRecoveryTrailers(base string, record RecoveryV1, encoded, digest string) string {
	trailers := []string{
		"A2A-Operation-Key: " + record.OperationKey,
		"A2A-Plan-Digest: " + record.PlanDigest,
		"A2A-Target: " + record.Target,
		"A2A-Prepared-Digest: " + record.PreparedDigest,
		"A2A-Recovery-Version: 1",
		"A2A-Recovery-Digest: " + digest,
		"A2A-Recovery-v1: " + encoded,
	}
	if base == "" {
		return strings.Join(trailers, "\n")
	}
	if head, ok := approvalBlockHead(base); ok {
		return head + "\n" + strings.Join(trailers, "\n")
	}
	return strings.TrimRight(base, "\n") + "\n\n" + strings.Join(trailers, "\n")
}

// approvedGatesTrailerName is the approval trailer's token. It is P2's constant,
// host.TrailerApprovedGates, never a second literal: the land copy and the land
// check key on that spelling.
const approvedGatesTrailerName = host.TrailerApprovedGates

// approvedGatesLine renders the trailer for a canonical gate list.
func approvedGatesLine(gates []string) string {
	return approvedGatesTrailerName + ": " + strings.Join(gates, ",")
}

// defaultCommitMessage is the title a write gets when its caller supplied none.
func defaultCommitMessage(artifactID string) string { return "a2a: submit " + artifactID }

// withApprovedGatesTrailer returns message with the approval trailer as its
// final paragraph, after a blank line (spec 04 §T1.3: the land copies the
// trailer from the final paragraph only). gates must already be canonical
// (contract.CanonicalApprovedGates). With no gates it returns message untouched,
// so an unapproved write keeps today's exact bytes. A caller who supplied no
// message gets the funnel's default title: the trailer alone is not a message.
func withApprovedGatesTrailer(message, artifactID string, gates []string) string {
	if len(gates) == 0 {
		return message
	}
	if message == "" {
		message = defaultCommitMessage(artifactID)
	}
	return strings.TrimRight(message, "\n") + "\n\n" + approvedGatesLine(gates)
}

// splitApprovedGatesTrailer undoes withApprovedGatesTrailer: it returns the
// message without the funnel's trailer paragraph and the gates it named. ok is
// false unless the message ends in exactly the canonical form the funnel writes
// (a blank line, then one `A2A-Approved-Gates: ` line with a sorted,
// repeat-free list of G1-G4), so a hand-edited or forged trailer is never
// peeled and stays visible to the reservation check.
func splitApprovedGatesTrailer(message string) (body string, gates []string, ok bool) {
	split := strings.LastIndex(message, "\n\n")
	if split < 0 {
		return message, nil, false
	}
	tail := message[split+2:]
	list, found := strings.CutPrefix(tail, approvedGatesTrailerName+": ")
	if !found || strings.Contains(list, "\n") {
		return message, nil, false
	}
	gates, valid := contract.CanonicalApprovedGates(strings.Split(list, ","))
	if !valid || len(gates) == 0 || approvedGatesLine(gates) != tail {
		return message, nil, false
	}
	return message[:split], gates, true
}

// builtByTrailerName is the build note's token (D-040 point 4, T4).
const builtByTrailerName = "A2A-Built-By"

// withBuildNote appends the build note as its OWN paragraph, between the
// caller's message and the funnel's trailer paragraph. The recovery and
// approval parsers read only the final paragraph or the last seven lines, so
// a paragraph above them leaves every one of them with the view it had before
// (T4's parser table). A build with no known commit writes no note, and the
// message is returned untouched. A caller who supplied no message gets the
// funnel's default title, because the note alone is not a message.
func withBuildNote(message, artifactID string, build version.Build) string {
	if build.Commit == "" {
		return message
	}
	if message == "" {
		message = defaultCommitMessage(artifactID)
	}
	return strings.TrimRight(message, "\n") + "\n\n" + builtByTrailerName + ": " + build.Stamp()
}

// splitBuildNote undoes withBuildNote: the message without the final
// paragraph and the stamp that paragraph carried. ok is false unless the
// message ends in exactly one `A2A-Built-By: a2a ` line after a blank line, so
// a forged or multi-line note is never peeled and stays visible to the
// reservation check.
func splitBuildNote(message string) (body, stamp string, ok bool) {
	split := strings.LastIndex(message, "\n\n")
	if split < 0 {
		return message, "", false
	}
	tail := message[split+2:]
	stamp, found := strings.CutPrefix(tail, builtByTrailerName+": a2a ")
	if !found || stamp == "" || strings.Contains(tail, "\n") {
		return message, "", false
	}
	return message[:split], builtByTrailerName + ": a2a " + stamp, true
}

// approvalBlockHead reports whether message's final paragraph is the funnel's
// approval trailer alone, and returns the message with trailing newlines
// removed when it is. Callers that append further trailers use it to join them
// to that paragraph with a single newline: a blank line in between would push
// the approval out of the final paragraph and the land would drop it.
func approvalBlockHead(message string) (string, bool) {
	head := strings.TrimRight(message, "\n")
	lines := strings.Split(head, "\n")
	start := len(lines)
	for start > 0 && strings.TrimSpace(lines[start-1]) != "" {
		start--
	}
	paragraph := lines[start:]
	if len(paragraph) == 0 {
		return "", false
	}
	for _, line := range paragraph {
		if !strings.HasPrefix(line, approvedGatesTrailerName+":") {
			return "", false
		}
	}
	return head, true
}

// appendFinalTrailer attaches one trailer line to message the way the funnel
// always has, as a paragraph of its own, except that when the message already
// ends in the approval trailer it joins that paragraph instead.
func appendFinalTrailer(message, line string) string {
	if head, ok := approvalBlockHead(message); ok {
		return head + "\n" + line
	}
	return message + "\n\n" + line
}
