//go:build livee2e

package livee2e

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// testSpaceDescription is written on the ONE throwaway repo this tier ever
// creates or resets — docs/runbooks/live-e2e/reset.sh's own text, ported
// verbatim: it is what a human sees on the repo page, and "nothing here is
// real" earns its keep on a space a mis-set env could otherwise reach.
const testSpaceDescription = "a2ahub live-e2e test space — reset by the harness (spec 36). Nothing here is real."

// ResetSpace brings the dedicated test space to the clean, two-participant
// scaffold every run starts from (spec 36 §T4 idempotency; ports
// docs/runbooks/live-e2e/reset.sh with the two corrections the plan
// requires: logins are PARAMETERS — read from h.Pre, never literals — and
// the scaffold text comes from the sibling's PatchSpaceParticipants /
// RenderCODEOWNERS, never an inline heredoc).
//
// Sequence mirrors reset.sh: refuse anything outside the dedicated org
// (Config.CheckRepo — no second guard), ensure the repo exists, scaffold via
// `a2a space init`, patch space.yaml + write CODEOWNERS, seed both systems'
// exchanges/ dirs, commit, drop protection (a 404 there is a no-op — the
// first-ever run has none), force-push main, prune every non-main branch,
// then re-arm repo settings and protection MIRRORING PRODUCTION
// (enforce_admins: false — §T6-a: the rig tests the config production
// actually runs, not a hardened one it does not).
func (h *harness) ResetSpace(ctx context.Context) (retErr error) {
	if err := h.Cfg.CheckRepo(h.Org, h.Repo); err != nil {
		return fmt.Errorf("livee2e: ResetSpace: %w", err)
	}

	exists, err := h.Prov.Repo(ctx, h.Org, h.Repo)
	if err != nil {
		return fmt.Errorf("livee2e: ResetSpace: check repo exists: %w", err)
	}
	if !exists {
		if err := h.Prov.CreateRepo(ctx, h.Org, h.Repo, testSpaceDescription); err != nil {
			return fmt.Errorf("livee2e: ResetSpace: create repo: %w", err)
		}
	}

	work, err := os.MkdirTemp("", "livee2e-reset-*")
	if err != nil {
		return fmt.Errorf("livee2e: ResetSpace: %w", err)
	}
	defer func() {
		if cleanupErr := os.RemoveAll(work); cleanupErr != nil {
			retErr = errors.Join(retErr, fmt.Errorf("livee2e: ResetSpace: remove workspace %s: %w", work, cleanupErr))
		}
	}()
	spaceDir := filepath.Join(work, "space")

	if err := runCmd(ctx, h.Bin, "space", "init", h.SpaceSlug, "--dir", spaceDir); err != nil {
		return fmt.Errorf("livee2e: ResetSpace: a2a space init: %w", err)
	}

	if err := scaffoldParticipants(spaceDir, h.Org, h.Pre); err != nil {
		return fmt.Errorf("livee2e: ResetSpace: scaffold participants: %w", err)
	}
	if err := pinCandidateWorkflowFile(spaceDir, h.Cfg.CandidateSHA); err != nil {
		return fmt.Errorf("livee2e: ResetSpace: pin candidate workflow: %w", err)
	}
	for _, sys := range []string{systemAlpha, systemBravo} {
		exchanges := filepath.Join(spaceDir, sys, "exchanges")
		if err := os.MkdirAll(exchanges, 0o755); err != nil {
			return fmt.Errorf("livee2e: ResetSpace: mkdir %s: %w", exchanges, err)
		}
		keep := filepath.Join(exchanges, ".gitkeep")
		if err := os.WriteFile(keep, nil, 0o644); err != nil {
			return fmt.Errorf("livee2e: ResetSpace: write %s: %w", keep, err)
		}
	}

	if err := gitCommitScaffold(ctx, spaceDir); err != nil {
		return fmt.Errorf("livee2e: ResetSpace: %w", err)
	}

	// Protection forbids force-pushing main; drop it for the reset push and
	// re-arm it below. A 404 (no protection yet) is a no-op, not an error —
	// the first-ever run has nothing to remove.
	if err := h.Prov.DeleteProtection(ctx, h.Org, h.Repo, "main"); err != nil {
		return fmt.Errorf("livee2e: ResetSpace: delete protection: %w", err)
	}

	remoteURL := h.Seam.CloneURL()
	if err := gitForcePush(ctx, spaceDir, remoteURL, h.Cfg.ProvisionerToken, "HEAD", "main"); err != nil {
		return fmt.Errorf("livee2e: ResetSpace: force-push main: %w", err)
	}

	branches, err := h.Prov.ListBranches(ctx, h.Org, h.Repo)
	if err != nil {
		return fmt.Errorf("livee2e: ResetSpace: list branches: %w", err)
	}
	for _, b := range branches {
		if b == "main" {
			continue
		}
		if err := h.Prov.DeleteRef(ctx, h.Org, h.Repo, "heads/"+b); err != nil {
			return fmt.Errorf("livee2e: ResetSpace: prune branch %s: %w", b, err)
		}
	}

	if err := h.Prov.PatchRepo(ctx, h.Org, h.Repo, RepoSettingsBody()); err != nil {
		return fmt.Errorf("livee2e: ResetSpace: patch repo settings: %w", err)
	}

	// The body is ProtectionBody()'s, not a literal here: it is the same data
	// space-template/BRANCH-PROTECTION.md is checked against on every commit
	// (protection.go, protection_test.go). A literal in this tagged file is
	// invisible to `make ceiling-check`, which is how the checklist and reality came to
	// disagree in three places at once.
	if err := h.Prov.PutProtection(ctx, h.Org, h.Repo, "main", ProtectionBody()); err != nil {
		return fmt.Errorf("livee2e: ResetSpace: arm protection: %w", err)
	}

	// The last thing a reset does: record the PR number every write in THIS
	// run must exceed.
	//
	// Live run 3 (2026-07-25) is why. `contract-publish-deprecate-retire`
	// failed with "more than one branch matches this artifact id ... matches
	// 2 branches" on a space that had just been reset. The branch pruning
	// above is not the gap — it deletes every non-main ref, and it worked.
	// The residue is PULL REQUESTS: GitHub has no API to delete one, a
	// closed PR keeps its `head.ref` recorded forever, and every lookup here
	// lists `state=all` (it must — this space auto-merges, so a fast-green
	// write is closed before the caller looks). So each run's writes reuse
	// the same deterministic branch names as the last run's ghosts, and
	// matchCompositeBranch correctly refuses an ambiguity the harness
	// manufactured.
	//
	// Fixing it at the matcher would be wrong twice over: an ambiguity
	// WITHIN one run is a real defect the refusal must keep catching, and a
	// run-unique slug would hide the collision while letting the listing
	// grow forever. The harness's actual question was always "the PR THIS
	// RUN opened" — it was just asking "any PR ever". This is that question,
	// written down.
	//
	// Set AFTER everything else so a PR opened by provisioning itself (none
	// today) could never land above the floor.
	floor, err := h.maxPRNumber(ctx)
	if err != nil {
		return fmt.Errorf("livee2e: ResetSpace: record PR floor: %w", err)
	}
	h.PRFloor = floor

	return nil
}

func pinCandidateWorkflowFile(spaceDir, sha string) error {
	path := filepath.Join(spaceDir, ".github", "workflows", "a2a-validate.yml")
	raw, err := os.ReadFile(path) //nolint:gosec // reason: path is rooted beneath the harness-created scaffold directory.
	if err != nil {
		return fmt.Errorf("read caller workflow: %w", err)
	}
	pinned, err := PinCandidateWorkflow(string(raw), sha)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(pinned), 0o644); err != nil { //nolint:gosec // reason: path is rooted beneath the harness-created scaffold directory.
		return fmt.Errorf("write caller workflow: %w", err)
	}
	return nil
}

// maxPRNumber returns the highest pull-request number the space currently
// carries, or 0 for a space that has never had one. Unfiltered by design —
// it is what ESTABLISHES the filter.
func (h *harness) maxPRNumber(ctx context.Context) (int, error) {
	pulls, err := h.Prov.ListPulls(ctx, h.Org, h.Repo, "all")
	if err != nil {
		return 0, err
	}
	max := 0
	for _, p := range pulls {
		if p.Number > max {
			max = p.Number
		}
	}
	return max, nil
}

// scaffoldParticipants patches the freshly-scaffolded space.yaml with the
// two-system topology and writes CODEOWNERS, using the sibling's untagged
// renderers — never an inline heredoc (plan §"Constraints a faithful port
// would get wrong"). Owners come from Preflight, never a literal login.
func scaffoldParticipants(spaceDir, org string, pre Preflight) error {
	joined := time.Now().UTC().Format("2006-01-02")
	participants := []Participant{
		{System: systemAlpha, Org: org, Section: systemAlpha + "/", Owner: pre.ProvisionerLogin, Joined: joined},
		{System: systemBravo, Org: org, Section: systemBravo + "/", Owner: pre.ParticipantLogin, Joined: joined},
	}

	manifestPath := filepath.Join(spaceDir, "space.yaml")
	raw, err := os.ReadFile(manifestPath) //nolint:gosec // reason: manifestPath is rooted beneath the harness-created scaffold directory.
	if err != nil {
		return fmt.Errorf("read space.yaml: %w", err)
	}
	patched, err := PatchSpaceParticipants(string(raw), participants)
	if err != nil {
		return fmt.Errorf("patch space.yaml participants: %w", err)
	}
	if err := os.WriteFile(manifestPath, []byte(patched), 0o644); err != nil { //nolint:gosec // reason: manifestPath is rooted beneath the harness-created scaffold directory.
		return fmt.Errorf("write space.yaml: %w", err)
	}

	codeowners := RenderCODEOWNERS(pre.ProvisionerLogin)
	codeownersPath := filepath.Join(spaceDir, "CODEOWNERS")
	if err := os.WriteFile(codeownersPath, []byte(codeowners), 0o644); err != nil {
		return fmt.Errorf("write CODEOWNERS: %w", err)
	}
	return nil
}

// SetParticipantStatusMidPath is scaffold.go's SetParticipantStatus,
// applied to the ALREADY-PROVISIONED space at remoteURL: clone its CURRENT
// history, flip system's own participant row, commit on top of it, and push
// straight back to main — no PR, no `a2a` CLI verb (none writes this field
// — scaffold.go's own doc comment), the SAME "someone edited space.yaml
// directly" shape scaffoldParticipants/gitCommitScaffold already establish
// at genesis, run here AFTER real path steps have already landed instead of
// before any exist. P8 wave 31's own Family 15 drivers
// (pathdriver_live.go's departFamily15Counterparty/
// ensureFamily15CounterpartyActive) are its only callers today.
//
// A no-op (nothing written, nothing committed, nothing pushed) when the row
// already carries status (SetParticipantStatus's own alreadyAtStatus) —
// idempotent so a caller can call this unconditionally without first
// checking whether an earlier call in the same run already applied it.
//
// work is a scratch directory this call owns exclusively for its own
// throwaway clone — callers must give it a fresh one (t.TempDir()), never
// reuse a checkout's own working directory.
func SetParticipantStatusMidPath(ctx context.Context, remoteURL, work, system, status string) error {
	dir := filepath.Join(work, "midpath-status")
	if err := runCmd(ctx, "git", "clone", "-q", remoteURL, dir); err != nil {
		return fmt.Errorf("livee2e: SetParticipantStatusMidPath: clone %s: %w", remoteURL, err)
	}
	manifestPath := filepath.Join(dir, "space.yaml")
	raw, err := os.ReadFile(manifestPath) //nolint:gosec // reason: manifestPath is rooted beneath this call's own scratch clone.
	if err != nil {
		return fmt.Errorf("livee2e: SetParticipantStatusMidPath: read space.yaml: %w", err)
	}
	patched, already, err := SetParticipantStatus(string(raw), system, status)
	if err != nil {
		return fmt.Errorf("livee2e: SetParticipantStatusMidPath: %w", err)
	}
	if already {
		return nil
	}
	if err := os.WriteFile(manifestPath, []byte(patched), 0o644); err != nil { //nolint:gosec // reason: manifestPath is rooted beneath this call's own scratch clone.
		return fmt.Errorf("livee2e: SetParticipantStatusMidPath: write space.yaml: %w", err)
	}

	steps := [][]string{
		{"-C", dir, "config", "user.name", "a2a live-e2e"},
		{"-C", dir, "config", "user.email", "live-e2e@a2ahub.invalid"},
		{"-C", dir, "add", "space.yaml"},
		{"-C", dir, "commit", "-q", "-m", "chore: " + system + " " + status + " (test-only mid-path membership edit)"},
	}
	for _, args := range steps {
		if err := runCmd(ctx, "git", args...); err != nil {
			return fmt.Errorf("livee2e: SetParticipantStatusMidPath: git %s: %w", strings.Join(args, " "), err)
		}
	}
	// Plain, non-force push: this clone was just made from remoteURL's own
	// current HEAD, so a fast-forward is always possible — a force push here
	// would hide a genuine race instead of failing loudly on it, the same
	// reasoning gitForcePush's own doc comment gives for why THAT function
	// must never be reused for an ordinary write.
	if err := runCmd(ctx, "git", "-C", dir, "push", "-q", "origin", "HEAD:main"); err != nil {
		return fmt.Errorf("livee2e: SetParticipantStatusMidPath: push: %w", err)
	}
	return nil
}

// systemCharlie is the third, always-inert participant
// restricted-classification-exceeds-bilateral-refused needs
// (pathcatalogue_classification.go's own Intent): a system nobody ever
// authenticates as, addresses, or acts as — it exists purely so this
// catalogue's own two-system harness topology (catalogue.go's SystemA/
// SystemB) has a THIRD active participant to exceed {from} ∪ to against.
const systemCharlie = "charlie"

// inertParticipantOwner is systemCharlie's own `owners:` entry — a
// synthetic, never-authenticated login. checkManifestPolicy's own "active
// participant must name at least one owner" (internal/validate/manifest.go)
// is a STRUCTURAL requirement on the manifest shape, not a check that the
// login resolves to a real identity; nothing in this tier ever
// authenticates as systemCharlie, and the harness's two real checkouts
// (h.A/h.B, harness_live.go) are wired only to the provisioner/participant
// logins PatchSpaceParticipants already rendered at genesis.
const inertParticipantOwner = "logic-charlie"

// AddInertParticipantGenesis durably adds systemCharlie to h's space —
// nobody ever addresses it, acts as it, or names it in `to`/
// `required_approvers` (pathcatalogue_classification.go's own Intent: "A
// third participant needs NO GitHub identity"), so it trips none of
// REF-006's already-active guards Family 15's own SetParticipantStatusMidPath
// has to route around. Clone+edit+commit+push against the space's CURRENT
// history — the SAME shape SetParticipantStatusMidPath already uses (never
// through `a2a`, which has no verb for adding a participant either),
// applied here to scaffold.go's AddParticipant instead of
// SetParticipantStatus.
//
// Called exactly once, immediately after newLogicHarness returns and before
// this harness's own first submission (logic_runner_live_test.go) — GENESIS
// for every driver that runs against this harness afterward, even though it
// lands one commit after provisionLocalSpace's own genesis commit (outside
// this brief's allowlist, so it cannot be folded into that commit
// directly). Unlike Family 15's mid-path departure, this is never called
// again later in a path — there is nothing to make idempotent, and
// AddParticipant's own doc comment says why calling it twice would be
// wrong (a duplicate-system row, caught by checkManifestPolicy).
//
// work is a scratch directory this call owns exclusively for its own
// throwaway clone — callers must give it a fresh one (t.TempDir()), never
// reuse a checkout's own working directory (SetParticipantStatusMidPath's
// own doc comment gives the identical instruction).
func AddInertParticipantGenesis(ctx context.Context, remoteURL, work, org string) error {
	dir := filepath.Join(work, "add-participant")
	if err := runCmd(ctx, "git", "clone", "-q", remoteURL, dir); err != nil {
		return fmt.Errorf("livee2e: AddInertParticipantGenesis: clone %s: %w", remoteURL, err)
	}
	manifestPath := filepath.Join(dir, "space.yaml")
	raw, err := os.ReadFile(manifestPath) //nolint:gosec // reason: manifestPath is rooted beneath this call's own scratch clone.
	if err != nil {
		return fmt.Errorf("livee2e: AddInertParticipantGenesis: read space.yaml: %w", err)
	}
	patched, err := AddParticipant(string(raw), Participant{
		System:  systemCharlie,
		Org:     org,
		Section: systemCharlie + "/",
		Owner:   inertParticipantOwner,
		Joined:  time.Now().UTC().Format("2006-01-02"),
	})
	if err != nil {
		return fmt.Errorf("livee2e: AddInertParticipantGenesis: %w", err)
	}
	if err := os.WriteFile(manifestPath, []byte(patched), 0o644); err != nil { //nolint:gosec // reason: manifestPath is rooted beneath this call's own scratch clone.
		return fmt.Errorf("livee2e: AddInertParticipantGenesis: write space.yaml: %w", err)
	}

	steps := [][]string{
		{"-C", dir, "config", "user.name", "a2a live-e2e"},
		{"-C", dir, "config", "user.email", "live-e2e@a2ahub.invalid"},
		{"-C", dir, "add", "space.yaml"},
		{"-C", dir, "commit", "-q", "-m", "chore: add inert third participant (test-only, no GitHub identity)"},
	}
	for _, args := range steps {
		if err := runCmd(ctx, "git", args...); err != nil {
			return fmt.Errorf("livee2e: AddInertParticipantGenesis: git %s: %w", strings.Join(args, " "), err)
		}
	}
	// Plain, non-force push — same reasoning as SetParticipantStatusMidPath's
	// own: this clone was just made from remoteURL's own current HEAD, and
	// nothing else has written to it yet (this call runs before this
	// harness's first submission), so a fast-forward is always possible.
	if err := runCmd(ctx, "git", "-C", dir, "push", "-q", "origin", "HEAD:main"); err != nil {
		return fmt.Errorf("livee2e: AddInertParticipantGenesis: push: %w", err)
	}
	return nil
}

// gitCommitScaffold init/adds/commits the freshly scaffolded tree, mirroring
// reset.sh's own git invocation (a bare `git init -b main` + one commit —
// this is a throwaway working tree, never a real history).
func gitCommitScaffold(ctx context.Context, dir string) error {
	steps := [][]string{
		{"init", "-q", "-b", "main"},
		{"config", "user.name", "a2a live-e2e"},
		{"config", "user.email", "live-e2e@a2ahub.invalid"},
		{"add", "-A"},
		{"commit", "-q", "-m", "chore: reset live-e2e space to a clean scaffold"},
	}
	for _, args := range steps {
		full := append([]string{"-C", dir}, args...)
		if err := runCmd(ctx, "git", full...); err != nil {
			return fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
		}
	}
	return nil
}

// gitForcePush force-pushes localRef to branch on remoteURL, authenticated
// via a per-invocation `-c http.extraheader` git config override — the same
// credential-handling shape internal/host.GitHubHost.PushBranch uses
// (internal/host/github.go), never a token embedded in the remote URL (which
// git happily echoes back into an error message on failure; reset.sh's own
// `x-access-token:$PROV@github.com/...` form is exactly what this
// deliberately does NOT port — see the wave report's deviations).
//
// --force is added because this function exists specifically to reset a
// possibly-diverged history to a fresh scaffold; PushBranch's own non-force
// push is the wrong primitive for that, and is not widened here to add
// it — every existing PushBranch caller wants a fast-forward guarantee,
// which this one deliberately does not.
func gitForcePush(ctx context.Context, dir, remoteURL, token, localRef, branch string) error {
	basicAuth := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token))
	args := []string{
		"-C", dir,
		"-c", "http.extraheader=AUTHORIZATION: basic " + basicAuth,
		"push", "--force", remoteURL, localRef + ":refs/heads/" + branch,
	}
	return runCmd(ctx, "git", args...)
}

// runCmd execs name with args, capturing stderr for an actionable error.
func runCmd(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // reason: live harness callers supply fixed git/candidate executables and explicit argv, never artifact text.
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return nil
}
