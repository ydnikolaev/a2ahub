// OP-206 `a2a sync` (spec 06 T1). This file's only package-level symbols
// are SyncCommand + NewSyncCommand — no shared helper, no package var,
// per this phase's plan Placement decision (avoids collision with
// P7/P8/P9's parallel verb files in this package).
package cli

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/ydnikolaev/a2ahub/internal/fold"
	"github.com/ydnikolaev/a2ahub/internal/host"
	"github.com/ydnikolaev/a2ahub/internal/release"
	"github.com/ydnikolaev/a2ahub/internal/space"
)

const statuslineRefreshBudget = 5 * time.Second

// defaultUpdateRepo (spec 19 T3 compiled-in update-repo default,
// overridable per machine via MachineConfig.Defaults["update_repo"]) is
// already declared package-level by cmd_update.go — reused verbatim here,
// not redeclared (this package's own anti-dup convention).

// SyncCommand implements `a2a sync`: fetches every connected space's
// mirror clone and calls the future internal/cache seam ("refresh local
// cache", §7.2 OP-206) — cache population is a documented no-op this
// phase (internal/cache is P7-owned, blocked_by: [P6], and does not exist
// at this phase's build time; spec 06 Open Q-A).
//
// Re-running internal/fold over every artifact in a space (the other
// half of §7.2's "fetch all connected spaces, refresh local cache/fold")
// needs both a place to persist the recomputed per-artifact state
// (internal/cache, P7) and an enumerate-every-artifact-in-a-space
// primitive that neither internal/space nor internal/fold exposes yet —
// this phase's `sync` therefore covers the mirror-refresh half only; see
// this phase's Deviations report.
type SyncCommand struct {
	projectConfigPath string
	machineConfigPath string
	projectRoot       string
	pending           PendingMarker

	loadProjectConfig func(path string) (space.ProjectConfig, error)
	loadMachineConfig func(path string) (space.MachineConfig, error)
	resolveMirror     func(projectRoot string, ref space.Ref, machine space.MachineConfig) string
	cloneOrFetch      func(ctx context.Context, dir, repoURL string, credential host.Credential) error
	resolveCredential credentialResolver
	// openHost asks a space's host whether its mirror needs a credential at all.
	openHost host.Opener
	// refreshUpdate is the spec 19 T3(b) consented-network-verb seam: `a2a
	// sync` is already the consented network verb, so it refreshes the T3
	// update-check cache synchronously (best-effort — never fails sync).
	// NewSyncCommand defaults it to a real release.NewChecker built against
	// release.NewGitHubSource; tests override it with a call-counting fake.
	refreshUpdate func(ctx context.Context)
	// refreshAvatars is the consented-network companion seam. Production
	// injects the project-local avatar cache from cmd/a2a after mirrors have
	// refreshed; errors are advisory because initials remain a complete UI.
	refreshAvatars func(ctx context.Context) error
	// cacheDir is the project's `.a2a/cache`: the heal below carries a renamed
	// space's pending markers over to its new id and drops the old read
	// projection. Empty skips that step (the config heal still runs).
	cacheDir string
	// writeFile is the config-write seam (the heal writes the project config).
	writeFile func(path string, data []byte, perm os.FileMode) error
	// onThisMachine reports whether the space at a repo URL is on this machine's
	// disk (the opened host's OnThisMachine capability). The heal runs only
	// there: a credential is looked up by space id, so a manifest on a host must
	// never re-key it, and `a2a space rename` refuses a hosted space anyway. Nil
	// means unknown, and unknown never heals.
	onThisMachine func(repoURL string) bool
}

// NewSyncCommand constructs the sync command. pending must not be nil
// (rails anti-pattern #10 — inject NewNoopPendingMarker() until P7
// lands). projectConfigPath/machineConfigPath/projectRoot mirror
// DoctorCommand's own constructor DI convention.
func NewSyncCommand(projectConfigPath, machineConfigPath, projectRoot string, pending PendingMarker) *SyncCommand {
	return &SyncCommand{
		projectConfigPath: projectConfigPath,
		machineConfigPath: machineConfigPath,
		projectRoot:       projectRoot,
		pending:           pending,
		loadProjectConfig: space.LoadProjectConfig,
		loadMachineConfig: space.LoadMachineConfig,
		resolveMirror:     space.ResolveMirrorLocation,
		cloneOrFetch:      space.CloneOrFetch,
		resolveCredential: space.ResolveCredential,
		refreshUpdate:     defaultRefreshUpdate(machineConfigPath),
		refreshAvatars:    func(context.Context) error { return nil },
		writeFile:         atomicWriteFile,
	}
}

// SetCacheDir injects the project's cache directory for the rename heal.
func (c *SyncCommand) SetCacheDir(dir string) { c.cacheDir = dir }

// SetHostOpener injects the host lookup that spares a space whose host needs no
// credential the resolution. It is not the heal's probe: there unknown means
// no, here a URL it cannot open (or no lookup at all) resolves a credential.
func (c *SyncCommand) SetHostOpener(open host.Opener) { c.openHost = open }

// refreshCredential is mirrorCredential for a host that needs one.
func (c *SyncCommand) refreshCredential(ctx context.Context, ref space.Ref, machine space.MachineConfig) host.Credential {
	if c.openHost != nil {
		if h, _, err := c.openHost(ref.RepoURL); err == nil && !initHostNeedsCredential(h) {
			return host.Credential{}
		}
	}
	return mirrorCredential(ctx, c.resolveCredential, ref.ID, machine)
}

// SetHostProbe injects the on-this-machine probe the rename heal requires.
func (c *SyncCommand) SetHostProbe(onThisMachine func(repoURL string) bool) {
	c.onThisMachine = onThisMachine
}

// defaultRefreshUpdate builds the production refreshUpdate seam: it
// resolves the T3 update-repo (compiled default, overridable via this
// machine's `defaults.update_repo`) and the T3 cache path once, then returns
// a release.NewChecker closure over them (spec 19 T3: "the checker func
// closes over Source only, not the updater" — D-021, structurally unable to
// reach the swap path). release.CachePath failing (an unusable
// os.UserCacheDir) degrades to a no-op refresh — sync must never fail on
// account of this best-effort seam.
func defaultRefreshUpdate(machineConfigPath string) func(ctx context.Context) {
	repo := defaultUpdateRepo
	if machine, err := space.LoadMachineConfig(machineConfigPath); err == nil {
		if v, ok := machine.Defaults["update_repo"]; ok && v != "" {
			repo = v
		}
	}
	cachePath, err := release.CachePath()
	if err != nil {
		return func(context.Context) {}
	}
	return release.NewChecker(release.NewGitHubSource(http.DefaultClient, "", repo), cachePath, time.Now)
}

// SetRefreshUpdateForTest overrides this command's injected T3 update-cache
// refresh seam (test-only DI, same convention as
// ContractCommand.SetClockForTest / RespondCommand.SetClockForTest):
// production always uses NewSyncCommand's own defaultRefreshUpdate; tests in
// package cli_test (this field is unexported) use this seam to assert
// refreshUpdate is called without performing a real network fetch.
func (c *SyncCommand) SetRefreshUpdateForTest(refreshUpdate func(ctx context.Context)) {
	c.refreshUpdate = refreshUpdate
}

// SetWriteFileForTest overrides the config-write seam the own-system heal writes
// through (test-only DI, same convention as SetRefreshUpdateForTest), so a test
// can make the write fail without relying on file modes.
func (c *SyncCommand) SetWriteFileForTest(writeFile func(path string, data []byte, perm os.FileMode) error) {
	c.writeFile = writeFile
}

// SetAvatarRefresher injects the project-local participant-avatar refresh.
// The CLI package owns only the invocation point; GitHub I/O and the cache
// format remain behind their core-package seams.
func (c *SyncCommand) SetAvatarRefresher(refresh func(ctx context.Context) error) {
	if refresh != nil {
		c.refreshAvatars = refresh
	}
}

// Name implements cli.Command.
func (c *SyncCommand) Name() string { return "sync" }

// Synopsis implements cli.Command.
func (c *SyncCommand) Synopsis() string {
	return "fetch all connected spaces' mirrors and refresh the local cache"
}

// Run implements cli.Command. Exit codes: 2 = usage (unexpected args); 1
// = one or more spaces failed to fetch/refresh; 0 = every connected space
// refreshed (including the trivial zero-connected-spaces case — sync is
// inherently idempotent, §7.2 tail: "refresh has no 'already done' state
// to detect").
func (c *SyncCommand) Run(ctx context.Context, args []string, stdio IO) int {
	statuslineRefresh := false
	if len(args) == 1 && args[0] == "--statusline-refresh" {
		statuslineRefresh = true
	} else if len(args) != 0 {
		_, _ = fmt.Fprintln(stdio.Stderr, "usage: a2a sync")
		_, _ = fmt.Fprintln(stdio.Stderr, workflowLine("loop-watch"))
		return 2
	}
	if statuslineRefresh {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, statuslineRefreshBudget)
		defer cancel()
	}

	// An absent project config (never ran `a2a init`/`a2a connect` yet) is
	// not a sync failure — there is simply nothing connected to refresh
	// (§7.2 tail: sync is inherently idempotent, no "already done" state
	// to detect, and the same applies to "nothing configured yet").
	cfg, _ := c.loadProjectConfig(c.projectConfigPath)
	// The machine config is optional (credential references, mirror-root
	// override, personal defaults, §7.4) — its absence is not a failure;
	// callers get the zero value (ResolveMirrorLocation's own project-
	// relative fallback then applies), same tolerant convention
	// ConnectCommand/DisconnectCommand already use for this file.
	machine, _ := c.loadMachineConfig(c.machineConfigPath)

	if len(cfg.Spaces) == 0 {
		_, _ = fmt.Fprintln(stdio.Stdout, "sync: no connected spaces")
		c.refreshAuxiliaryCaches(ctx, stdio, !statuslineRefresh)
		return 0
	}

	allOK := true
	for i := range cfg.Spaces {
		ref := cfg.Spaces[i]
		dir := c.resolveMirror(c.projectRoot, ref, machine)
		credential := c.refreshCredential(ctx, ref, machine)
		fetchErr := c.cloneOrFetch(ctx, dir, ref.RepoURL, credential)
		// A space renamed with `a2a space rename` now declares a new id and
		// lists this config's id among its previous ids: bring the config up to
		// it, before the id is used for anything below.
		if fetchErr == nil {
			if healed, ok := c.healRenamedSpace(stdio, &cfg, i, dir, machine); ok {
				ref = healed
				if newDir := c.resolveMirror(c.projectRoot, ref, machine); newDir != dir {
					// An unpinnable mirror location (see spaceRenameHealer.heal):
					// fetch it where the renamed entry now resolves.
					dir = newDir
					fetchErr = c.cloneOrFetch(ctx, dir, ref.RepoURL, credential)
				}
			}
		}
		// A participant renamed with `a2a space rename-system` lists this
		// config's own system among its previous ids: bring the config up to it.
		if fetchErr == nil && !c.healRenamedSystem(stdio, &cfg, ref, dir) {
			allOK = false
		}
		if fetchErr != nil {
			allOK = false
			_, _ = fmt.Fprintf(stdio.Stderr, "sync: %s: %v\n", ref.ID, fetchErr)
			continue
		}
		if reconciler, ok := c.pending.(PendingMarkerReconciler); ok {
			if err := reconciler.ReconcilePending(ref.ID, dir); err != nil {
				allOK = false
				_, _ = fmt.Fprintf(stdio.Stderr, "sync: %s: pending-marker reconciliation failed: %v\n", ref.ID, err)
				continue
			}
		}
		// Cache-refresh seam call (this phase's convention: spaceID set,
		// artifactID empty, a zero WriteResult — see PendingMarker's doc
		// comment in adapters.go).
		if err := c.pending.MarkPending(ctx, ref.ID, "", space.WriteResult{}); err != nil {
			allOK = false
			_, _ = fmt.Fprintf(stdio.Stderr, "sync: %s: cache-refresh seam failed: %v\n", ref.ID, err)
			continue
		}
		_, _ = fmt.Fprintf(stdio.Stdout, "sync: %s: refreshed\n", ref.ID)
	}

	// spec 19 T3(b): sync is already the consented network verb, so it
	// refreshes the T3 update-check cache synchronously, once, regardless of
	// the mirror-refresh outcome above (best-effort — never fails sync).
	c.refreshAuxiliaryCaches(ctx, stdio, !statuslineRefresh)

	if !allOK {
		return 1
	}
	return 0
}

// healRenamedSpace updates cfg.Spaces[idx] — and the config file — when the
// mirror in dir declares a new space id and lists the entry's id among its
// previous ids (`a2a space rename`). It reports the healed ref. Any other
// mismatch between the config id and the manifest is left alone: that is
// `a2a connect`'s and `a2a doctor`'s to name, and the evidence this heal acts on
// is the manifest's own previous_ids, never a guess. A failed heal is reported
// and the old id keeps working (it resolves through previous_ids); a later sync
// repeats it.
func (c *SyncCommand) healRenamedSpace(stdio IO, cfg *space.ProjectConfig, idx int, dir string, machine space.MachineConfig) (space.Ref, bool) {
	manifest, err := space.ReadMirrorManifest(dir)
	if err != nil || !spaceRenameWanted(*cfg, idx, manifest) {
		return space.Ref{}, false
	}
	oldID := cfg.Spaces[idx].ID
	if c.onThisMachine == nil || !c.onThisMachine(cfg.Spaces[idx].RepoURL) {
		_, _ = fmt.Fprintf(stdio.Stderr, "sync: %s: the space now calls itself %s, but it is not on this machine, so .a2a/config.yaml is left as it is; a credential here is keyed by the space id. If the rename is meant, run `a2a disconnect %s`, then `a2a connect` it again under %s\n", oldID, manifest.Space, oldID, manifest.Space)
		return space.Ref{}, false
	}
	healer := spaceRenameHealer{configPath: c.projectConfigPath, cacheDir: c.cacheDir, machine: machine, writeFile: c.writeFile}
	healed, err := healer.heal(cfg, oldID, manifest.Space)
	if err != nil {
		spaceRefuse(stdio, "sync: update "+c.projectConfigPath+" for the renamed space "+oldID,
			fmt.Sprintf("the space was renamed to %s, but the config could not be updated: %v", manifest.Space, err),
			"fix the cause named above and run `a2a sync` again; "+oldID+" keeps working meanwhile, because the space lists it in previous_ids")
		return space.Ref{}, false
	}
	if !healed {
		return space.Ref{}, false
	}
	_, _ = fmt.Fprintf(stdio.Stdout, "sync: %s: the space was renamed to %s — %s updated (mirror and pending writes kept)\n", oldID, manifest.Space, c.projectConfigPath)
	return cfg.Spaces[idx], true
}

// healRenamedSystem rewrites this repository's own `system:` when the space's
// manifest has renamed it (`a2a space rename-system`): cfg.System is no longer a
// participant, and the participant that lists it among its previous ids is the
// system it became. Inside one space the G4-gated manifest is the authority
// members already trust for membership, so no local record is kept. It acts only
// where the existing onThisMachine probe says yes (unknown never heals), and a
// second sync finds cfg.System current and changes nothing.
//
// It reports false when a heal was due and could not be done: the config is
// shared by every connected space and so cannot follow a rename in one of them,
// the participant the manifest names is not a member, or the write failed. The
// caller counts that against the sync's verdict, so a run that left the repository
// on a stale id does not read as clean; the next sync repeats the heal.
func (c *SyncCommand) healRenamedSystem(stdio IO, cfg *space.ProjectConfig, ref space.Ref, dir string) bool {
	manifest, err := space.ReadMirrorManifest(dir)
	if err != nil || cfg.System == "" {
		return true
	}
	for _, p := range manifest.Participants {
		if p.System == cfg.System {
			return true
		}
	}
	current := manifest.CanonicalSystem(cfg.System)
	if current == cfg.System {
		return true
	}
	if c.onThisMachine == nil || !c.onThisMachine(ref.RepoURL) {
		_, _ = fmt.Fprintf(stdio.Stderr, "sync: %s: the space now calls this system %s, but it is not on this machine, so %s is left as it is\n", ref.ID, current, c.projectConfigPath)
		return true
	}
	old := cfg.System
	action := "sync: update " + c.projectConfigPath + " for the renamed system " + old
	// The manifest is data from the space: only a well-formed id of a current
	// member is written into this repository's config.
	participant := spaceRenameSystemParticipant(manifest, current)
	if !spaceSystemIDPattern.MatchString(current) || participant == nil || participant.Status != fold.MembershipMember {
		spaceRefuse(stdio, action,
			fmt.Sprintf("the space names %q as the new id of %s, which is not a current member of %s", current, old, ref.ID),
			"ask the space's owner to check `a2a space show`; this repository's config is left as it is")
		return false
	}
	if others := spaceRenameSystemSharedWith(*cfg, ref.ID); len(others) > 0 {
		spaceRefuse(stdio, action, spaceRenameSystemSharedText(old, current, others),
			spaceRenameSystemSharedHint)
		return false
	}
	healed, err := spaceRenameSystemHealer{configPath: c.projectConfigPath, writeFile: c.writeFile}.heal(cfg, current)
	if err != nil {
		spaceRefuse(stdio, action,
			fmt.Sprintf("the space renamed this system to %s, but the config could not be updated: %v", current, err),
			"fix the cause named above and run `a2a sync` again")
		return false
	}
	if healed {
		_, _ = fmt.Fprintf(stdio.Stdout, "sync: %s: this system was renamed %s -> %s — %s updated\n", ref.ID, old, current, c.projectConfigPath)
	}
	return true
}

func (c *SyncCommand) refreshAuxiliaryCaches(ctx context.Context, stdio IO, refreshAvatars bool) {
	if refreshAvatars {
		if err := c.refreshAvatars(ctx); err != nil {
			_, _ = fmt.Fprintf(stdio.Stderr, "sync: avatars: %v — keeping cached avatars and monogram fallbacks\n", err)
		}
	}
	c.refreshUpdate(ctx)
}

var _ Command = (*SyncCommand)(nil)
