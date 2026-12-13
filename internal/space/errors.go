// Package space implements the §4.2 space layout model, space.yaml
// manifest load, project/machine configuration (§7.4), credential
// resolution (§7.4/§10.5), mirror clones, and the D-002/D-026 write funnel.
// internal/space orchestrates internal/host; it is the only a2ahub package
// that calls into it (ADR-001).
//
// Validate/schema checks are consumed through this package's own
// consumer-side interfaces (ManifestValidator, SubmitValidator) — never a
// direct import of internal/validate/internal/schema, which are built in
// parallel by another wave of this epic (spec 05 §11 Amendments,
// plan 05 Placement decisions). cmd/a2a (P6) wires the real engines.
package space

import "errors"

// Sentinel errors, one per failure class (P1 idiom: internal/artifact).
var (
	// ErrInvalidSystemID is returned when a system id fails
	// internal/artifact's id-grammar shape check (§4.2 layout builder
	// guard).
	ErrInvalidSystemID = errors.New("space: invalid system id")

	// ErrWrongSection is returned when a write-funnel file path is outside
	// the authoring system's own section (and not under decisions/, the
	// one funnel-level exception) — refused before any git action.
	ErrWrongSection = errors.New("space: file path outside authoring system's section")

	// ErrStaleBinaryVersion is returned by the write funnel when the
	// injected binary version is older than space.yaml's
	// min_binary_version pin (CC-085, §7.3): the funnel refuses to write,
	// stays read-only, and the caller must surface a loud warning.
	ErrStaleBinaryVersion = errors.New("space: local binary version older than space.yaml min_binary_version")

	// ErrInvalidVersion is returned when a version string (binary version
	// or min_binary_version) cannot be parsed as dotted-integer semver.
	// The CC-085 guard fails CLOSED on this (refuses the write) rather
	// than silently permitting an unverifiable version.
	ErrInvalidVersion = errors.New("space: invalid version string")

	// ErrNonGitTarget is returned by the mirror-clone step when the
	// target directory exists, is non-empty, and is not a git repository.
	ErrNonGitTarget = errors.New("space: mirror target exists and is not a git repository")

	// ErrInvalidCredentialReference is returned when a machine-config
	// credential value does not match the env:<VAR> or cmd:<argv...>
	// shape (§7.4 Placement decision) — a config-load-time guard that
	// structurally keeps literal secrets out of the file.
	ErrInvalidCredentialReference = errors.New("space: invalid credential reference")

	// ErrCredentialUnresolved is returned when neither the explicit
	// A2A_* env var nor the configured reference resolves to a secret
	// (Open Q1 RESOLVED precedence) — never falls back to a literal.
	ErrCredentialUnresolved = errors.New("space: credential unresolved")

	// ErrCredentialCommandFailed is returned when a configured cmd:<argv...>
	// reference cannot produce a secret: the command does not start, exits
	// non-zero, or prints nothing. The setting exists and is broken, which is
	// not "nothing configured", so it deliberately does NOT wrap
	// ErrCredentialUnresolved: a caller that treats a missing credential as a
	// normal case (feedback's local inbox, D-039) must still refuse this one
	// (go-conventions.md anti-pattern #22, local-space-2026-10 spec 08 US-4).
	ErrCredentialCommandFailed = errors.New("space: credential command failed")

	// ErrMissingVerb is returned when a SubmitRequest names no verb. The
	// verb is part of the deterministic branch name, so an unnamed write
	// would share a branch with every other write on the same artifact —
	// the defect that made `ack` then `accept` lose the accept. Refused at
	// the funnel rather than defaulted, so a new caller cannot regress it.
	ErrMissingVerb = errors.New("space: submit request names no verb")

	// ErrInvalidBranchSegment is returned when a write's system, verb, or
	// artifact id would not survive being rendered into the funnel's
	// deterministic branch — a slash (which silently nests the ref and
	// breaks the idempotency lookup), a character git refuses in a ref, or
	// an empty segment. Refused BEFORE any git action, so the failure names
	// the field rather than arriving later in git's own words after a
	// commit already exists.
	ErrInvalidBranchSegment = errors.New("space: write branch segment is not usable in a ref name")

	// ErrInvalidOperationKey is returned when a caller opts into semantic
	// idempotency with a key that is not the canonical op-v1 SHA-256 shape.
	ErrInvalidOperationKey = errors.New("space: invalid operation key")

	// ErrOperationMismatch refuses adoption of a PR found on an operation
	// branch when its body does not carry matching operation metadata.
	ErrOperationMismatch = errors.New("space: operation branch metadata does not match the requested intent")

	// ErrForkFallbackUnavailable is returned when a write opted into the
	// P28 fork fallback, the push was refused for lack of write access,
	// and no fork could be used — either the host profile has no fork
	// capability, or the fork could not be created. The error names the
	// manual fork+PR path, which always works.
	ErrForkFallbackUnavailable = errors.New("space: push forbidden and no fork available")

	// ErrManifestInvalid is returned when space.yaml fails structural
	// YAML parse.
	ErrManifestInvalid = errors.New("space: manifest is not valid yaml")

	// ErrConsumesInvalid is returned when a consumes.yaml fails structural
	// YAML parse.
	ErrConsumesInvalid = errors.New("space: consumes is not valid yaml")

	// ErrMirrorLocked is returned when another process still holds a lock
	// on the mirror after this process's own wait budget elapsed — either
	// git's own lock files (index.lock, HEAD.lock, a branch ref lock, or
	// config.lock; see mirror.go's checkoutRemoteHead/indexLockWaitBudget),
	// or the coarser, mirror-directory-wide advisory lock the write funnel
	// holds across its whole mutate-commit-push span (see
	// mirrorlock.go's AcquireMirrorLock/mirrorLockWaitBudget). Both name
	// the same underlying fact from the caller's point of view: the
	// mirror is a shared cache (mirror_root puts every project's clone of
	// a space in one place), something else is using it right now, and
	// the write funnel is idempotent by head branch — so the caller's
	// safe next move is simply to re-run.
	ErrMirrorLocked = errors.New("space: mirror is locked by a concurrent git process; re-run")

	// ErrSymlinkWrite is returned when any existing component of a funnel
	// destination is a symbolic link. Artifact paths are data from the write
	// request; following a repository-controlled link could redirect an
	// otherwise section-valid write outside the clone.
	ErrSymlinkWrite = errors.New("space: write destination crosses a symbolic link")
)

// Error is the small typed error every exported operation in this package
// returns on failure. It always wraps one of the sentinels above so
// callers can use errors.Is/As; it never panics on bad input.
type Error struct {
	// Op names the failing operation (e.g. "NewLayout", "Submit").
	Op string
	// Input is the offending input, kept for diagnostics (may be empty).
	Input string
	// Err is the wrapped sentinel (see the vars above).
	Err error
}

func (e *Error) Error() string {
	if e.Input == "" {
		return "space: " + e.Op + ": " + e.Err.Error()
	}
	return "space: " + e.Op + ": " + e.Input + ": " + e.Err.Error()
}

func (e *Error) Unwrap() error { return e.Err }
