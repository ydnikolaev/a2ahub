// OP-217 `a2a update` (spec 19 T1). This file's only package-level symbols
// are UpdateCommand + NewUpdateCommand plus its own uniquely-named,
// file-private helpers (update* prefix / defaultUpdate* prefix) — no shared
// helper, no package var, per this package's established plan Placement
// convention (avoids collision with the other parallel verb files in this
// same package, e.g. cmd_doctor.go, cmd_sync.go).
//
// This file ORCHESTRATES the shipped internal/release primitives; it never
// hand-sequences Download/Verify/SelfCheckVersion/Swap — release.Apply is
// the package's only safe entry point for that pipeline (an early audit
// closed exactly the exec-before-verify gap that hand-sequencing would
// reopen).
package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/ydnikolaev/a2ahub/internal/release"
	"github.com/ydnikolaev/a2ahub/internal/space"
	"github.com/ydnikolaev/a2ahub/internal/surface"
	"github.com/ydnikolaev/a2ahub/internal/version"
)

// defaultUpdateRepo aliases the release-package SSOT (release.DefaultUpdateRepo)
// so the verb and the notice-checker wiring resolve the same product repo.
//
// (superseded doc) the compiled-in "<owner>/<name>" of the product repo
// (spec 19 T3), overridable via machine config `defaults.update_repo`
// (the publish-prep public-repo transition is a one-line default flip).
const defaultUpdateRepo = release.DefaultUpdateRepo

// UpdateCommand implements `a2a update` (OP-217): resolve -> verify -> swap,
// fail-closed at every step, plus `--check`/`--json` report-only modes.
type UpdateCommand struct {
	binaryVersion string
	// build is the binary's full identity (D-040). A local build is left in
	// place: it is never downloaded over, because `make deliver-install` is how new
	// code reaches it. The zero value is a release build.
	build             version.Build
	projectConfigPath string
	machineConfigPath string
	projectRoot       string
	updateRepo        string

	// The following are real-implementation-backed seams (rails DI, same
	// convention as DoctorCommand/SyncCommand): NewUpdateCommand defaults
	// every one of them to the real internal/release/internal/space/stdlib
	// operation; tests override individual fields to drive the full
	// resolve/verify/swap pipeline without network, exec, or a real swap of
	// the test binary.
	source            func(repo string) release.Source
	cachePath         func() (string, error)
	resolveExec       func() (string, error)
	runner            release.Runner
	httpClient        *http.Client
	isTTY             func() bool
	confirm           func(prompt string, stdio IO) bool
	loadProjectConfig func(path string) (space.ProjectConfig, error)
	loadMachineConfig func(path string) (space.MachineConfig, error)
	resolveMirror     func(projectRoot string, ref space.Ref, machine space.MachineConfig) string
	readFile          func(path string) ([]byte, error)
	verifier          func(repo string) release.Verifier

	// whatsnewRunner execs the just-swapped NEW binary's own `whatsnew`
	// verb (P31 wave 5) so the post-update digest always reflects the
	// binary that is actually on disk now, never an in-process render of
	// a corpus this (old) process embedded. Defaults to release.DefaultRunner
	// (the same os/exec seam SelfCheckVersion uses); tests override it with a
	// canned Runner.
	whatsnewRunner release.Runner

	// postSwapRunner execs the just-swapped NEW binary inside a project
	// directory — the ONE seam for "run the new binary as itself, in the
	// project it now owns" (renamed from companionRunner: P4,
	// judge-the-thing-2026-08 spec 04 §T1 — it now has two callers and
	// neither name nor doc should describe only one). Two consumers:
	//   - refreshManagedNotificationComponents repairs a2a-managed
	//     component installations recorded in machine config, preserving VS
	//     Code profile ownership and never enabling a disabled channel.
	//   - refreshInstalledSkill execs the child's own `skill install --refresh`
	//     so the copy a repository keeps is refreshed from the CHILD's embed
	//     and stamped with the CHILD's own version — never this (old)
	//     process's embedded tree, which is what it did before this rename
	//     (1c5feb9a onward: every update silently downgraded the manual
	//     under an upgraded stamp).
	postSwapRunner func(context.Context, string, string, ...string) error
}

// NewUpdateCommand constructs the update command. binaryVersion is this
// build's own version stamp (injected rather than read from a build var so
// tests control it, same convention as NewDoctorCommand).
// projectConfigPath/machineConfigPath/projectRoot mirror the rest of this
// package's DI convention (`.a2a/config.yaml`, `~/.config/a2a/config.yaml`,
// and the project root used to resolve each connected space's mirror
// directory when a space's config entry has no absolute mirror location).
func NewUpdateCommand(binaryVersion, projectConfigPath, machineConfigPath, projectRoot string) *UpdateCommand {
	return &UpdateCommand{
		binaryVersion:     binaryVersion,
		projectConfigPath: projectConfigPath,
		machineConfigPath: machineConfigPath,
		projectRoot:       projectRoot,
		updateRepo:        defaultUpdateRepo,
		source: func(repo string) release.Source {
			return release.NewGitHubSource(http.DefaultClient, "", repo)
		},
		cachePath:         release.CachePath,
		resolveExec:       defaultUpdateResolveExec,
		runner:            nil, // release.Apply defaults to release.DefaultRunner
		httpClient:        http.DefaultClient,
		isTTY:             defaultUpdateIsTTY,
		confirm:           defaultUpdateConfirm,
		loadProjectConfig: space.LoadProjectConfig,
		loadMachineConfig: space.LoadMachineConfig,
		resolveMirror:     space.ResolveMirrorLocation,
		readFile:          os.ReadFile,
		// Real keyless-cosign verification (checksum-first, then the asset's
		// .cosign.bundle against this repo's release-workflow OIDC identity).
		// repo is the resolved update_repo, so a repo rename flows through.
		verifier:       func(repo string) release.Verifier { return release.KeylessVerifier(repo) },
		whatsnewRunner: release.DefaultRunner,
		postSwapRunner: func(ctx context.Context, executable, dir string, args ...string) error {
			cmd := exec.CommandContext(ctx, executable, args...)
			cmd.Dir = dir
			return cmd.Run()
		},
	}
}

// WithBuild sets the binary's full identity and returns the command. Without
// it the command behaves as a release build, as it always has.
func (c *UpdateCommand) WithBuild(b version.Build) *UpdateCommand {
	c.build = b
	return c
}

// Name implements cli.Command.
func (c *UpdateCommand) Name() string { return "update" }

// Synopsis implements cli.Command.
func (c *UpdateCommand) Synopsis() string {
	return "resolve, verify, and atomically swap to the latest release (OP-217)"
}

// updateJSON is the `--json` machine-readable shape (spec 19 T1 flag
// table), with additive managed-component outcomes on a full P49 update.
type updateJSON struct {
	Current         string `json:"current"`
	Latest          string `json:"latest"`
	UpdateAvailable bool   `json:"update_available"`
	Floor           string `json:"floor"`
	FloorSpace      string `json:"floor_space"`
	Required        bool   `json:"required"`
	// LocalBuild is set only for a build `make deliver-install` put on this machine
	// (D-040 point 5); a release's JSON keeps its bytes.
	LocalBuild bool                  `json:"local_build,omitempty"`
	Components []updateComponentJSON `json:"components,omitempty"`
}

type updateComponentJSON struct {
	Channel string `json:"channel"`
	Profile string `json:"profile,omitempty"`
	Status  string `json:"status"`
	Error   string `json:"error,omitempty"`
}

// Run implements cli.Command. Exit codes (spec 19 T1): 2 = usage error; 1 =
// resolve/floor/swap error; 0 = up to date / cancelled / successful update;
// 10 = `--check` reports an update is available (severity-code idiom, §7.5).
func (c *UpdateCommand) Run(ctx context.Context, args []string, stdio IO) int {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	fs.SetOutput(stdio.Stderr)
	checkFlag := fs.Bool("check", false, "report only: never downloads or swaps")
	jsonFlag := fs.Bool("json", false, "machine-readable output")
	yesFlag := fs.Bool("yes", false, "skip the interactive confirmation")
	allowUnsignedFlag := fs.Bool("allow-unsigned", false, "proceed when NO signature bundle exists for the asset (never overrides a FAILED signature or a checksum mismatch)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		_, _ = fmt.Fprintln(stdio.Stderr, "usage: a2a update [--check] [--json] [--yes] [--allow-unsigned]")
		_, _ = fmt.Fprintln(stdio.Stderr, workflowLine("loop-contract-change"))
		return 2
	}

	// A local build neither downloads nor swaps: new code arrives with
	// `make deliver-install`, and the released binary is one install.sh away (T5).
	if c.build.IsLocal() {
		if *jsonFlag {
			return encodeUpdateJSON(stdio, updateJSON{Current: c.build.Version, LocalBuild: true})
		}
		stamp := c.build
		stamp.Commit = shortSHA(stamp.Commit)
		_, _ = fmt.Fprintf(stdio.Stdout, "a2a: local build %s — left in place; new code arrives with make deliver-install. To return to the released binary: sh scripts/install.sh\n", stamp.Stamp())
		return 0
	}

	// Project/machine config are best-effort, same tolerant convention
	// SyncCommand uses: no `a2a init`/`a2a connect` yet, or no machine
	// config at all, is not a fatal error — it just means no floor
	// constraint and the compiled-in update repo.
	cfg, _ := c.loadProjectConfig(c.projectConfigPath)
	machine, _ := c.loadMachineConfig(c.machineConfigPath)

	repo := c.updateRepo
	if v, ok := machine.Defaults["update_repo"]; ok && v != "" {
		repo = v
	}

	floor, floorSpace := c.computeFloor(cfg, machine)

	src := c.source(repo)
	latestRel, err := src.Latest(ctx)
	if err != nil {
		_, _ = fmt.Fprintf(stdio.Stderr, "update: %v\n", err)
		return 1
	}

	dec, err := release.Resolve(c.binaryVersion, latestRel.Version, latestRel, floor, floorSpace)
	if err != nil {
		_, _ = fmt.Fprintf(stdio.Stderr, "update: %v\n", err)
		return 1
	}

	// Best-effort cache refresh (T1 step 5 / T3(c)): every live invocation
	// (--check and full) refreshes the cache so the notice clears
	// everywhere. A cache-path or write failure is never fatal to the verb
	// itself.
	if cp, cpErr := c.cachePath(); cpErr == nil {
		_ = release.WriteCheck(cp, release.CheckState{
			CheckedAt: time.Now(),
			Latest:    latestRel.Version,
			Source:    src.Name(),
		})
	}

	// update_available / required come from the shared release.Info SSOT (not
	// re-derived here) so this object agrees value-for-value with the cache
	// UpdateNotice that inbox --json / MCP a2a_read render.
	info := release.Info(dec.Current, dec.Latest, dec.Floor, dec.FloorSpace)

	jsonResult := updateJSON{
		Current:         info.Current,
		Latest:          info.Latest,
		UpdateAvailable: info.UpdateAvailable,
		Floor:           info.Floor,
		FloorSpace:      info.FloorSpace,
		Required:        info.Required,
	}
	encodeJSON := func() int { return encodeUpdateJSON(stdio, jsonResult) }

	if *checkFlag {
		if *jsonFlag {
			if code := encodeJSON(); code != 0 {
				return code
			}
		} else {
			if dec.UpToDate {
				_, _ = fmt.Fprintf(stdio.Stdout, "a2a: up to date (v%s)\n", dec.Current)
			} else {
				_, _ = fmt.Fprintf(stdio.Stdout, "a2a: update available v%s -> v%s — run a2a update\n", dec.Current, dec.Latest)
			}
		}
		if dec.UpToDate {
			return 0
		}
		return 10
	}

	// Full update path (spec 19 T1 steps 2-5).
	if dec.UpToDate {
		if *jsonFlag {
			return encodeJSON()
		}
		_, _ = fmt.Fprintf(stdio.Stdout, "a2a: already up to date (v%s)\n", dec.Current)
		return 0
	}
	if dec.BelowFloor {
		if *jsonFlag {
			_ = encodeJSON()
		}
		_, _ = fmt.Fprintf(stdio.Stderr, "update: latest v%s is below floor v%s pinned by %s\n", dec.Latest, dec.Floor, dec.FloorSpace)
		return 1
	}

	if !*yesFlag {
		if !c.isTTY() {
			_, _ = fmt.Fprintln(stdio.Stderr, "refusing to update without --yes (non-interactive)")
			return 2
		}
		prompt := fmt.Sprintf(
			"a2a update: v%s -> v%s (%s)\nasset: a2a-<os>-<arch> (checksum + keyless-cosign signature verified after download)\nproceed? [y/N] ",
			dec.Current, dec.Latest, latestRel.Commit,
		)
		if !c.confirm(prompt, stdio) {
			_, _ = fmt.Fprintln(stdio.Stdout, "update: cancelled")
			return 0
		}
	}

	execPath, err := c.resolveExec()
	if err != nil {
		_, _ = fmt.Fprintf(stdio.Stderr, "update: %v\n", err)
		return 1
	}

	res, err := release.Apply(ctx, c.binaryVersion, release.ApplyOptions{
		Client:        c.httpClient,
		Token:         release.ResolveToken(),
		Target:        latestRel,
		ExecPath:      execPath,
		AllowUnsigned: *allowUnsignedFlag,
		Verifier:      c.verifier(repo),
		Run:           c.runner,
	})
	if err != nil {
		switch {
		case errors.Is(err, release.ErrSignatureUnverified):
			_, _ = fmt.Fprintf(stdio.Stderr, "update: %v (no cosign bundle for this asset — pass --allow-unsigned to proceed)\n", err)
		case errors.Is(err, release.ErrSignatureInvalid):
			_, _ = fmt.Fprintf(stdio.Stderr, "update: %v — refusing; a present-but-invalid signature is never overridable\n", err)
		default:
			_, _ = fmt.Fprintf(stdio.Stderr, "update: %v\n", err)
		}
		return 1
	}

	if !*jsonFlag {
		_, _ = fmt.Fprintf(stdio.Stdout, "a2a: updated v%s -> v%s (%s)\n", res.FromVersion, res.ToVersion, res.Commit)
	}
	jsonResult.Components = c.refreshManagedNotificationComponents(ctx, execPath, machine, stdio)
	if *jsonFlag {
		if code := encodeJSON(); code != 0 {
			return code
		}
	}

	// P31 wave 5: hand the agent the release directives for the range it
	// just crossed, and refresh the installed skill manual — both
	// BEST-EFFORT (the update above already succeeded; neither step may
	// change the exit code).
	if !*jsonFlag {
		c.printPostUpdateDigest(ctx, execPath, res, stdio)
	}
	c.refreshInstalledSkill(ctx, execPath, res, stdio, *jsonFlag)

	return 0
}

// refreshManagedNotificationComponents repairs the exact a2a-owned companion
// installs after the core swap. Optional component failure never rolls the
// verified CLI back; it is reported and remains visible to `notifications
// status`. A channel with no enrolled project is disabled and is not touched.
func (c *UpdateCommand) refreshManagedNotificationComponents(
	ctx context.Context,
	execPath string,
	machine space.MachineConfig,
	stdio IO,
) []updateComponentJSON {
	var results []updateComponentJSON
	if c.postSwapRunner == nil {
		return results
	}
	rootForChannel := make(map[string]string)
	for _, project := range machine.Notifications.Projects {
		for _, channel := range project.Channels {
			if rootForChannel[channel] == "" {
				rootForChannel[channel] = project.Root
			}
		}
	}
	for _, component := range machine.Notifications.Components {
		root := rootForChannel[component.Channel]
		if root == "" {
			continue
		}
		result := updateComponentJSON{
			Channel: component.Channel, Profile: component.Profile, Status: "updated",
		}
		args := []string{"notifications", "install", "--channel", component.Channel, "--project", root, "--json"}
		if component.Profile != "" {
			args = append(args, "--profile", component.Profile)
		}
		if component.CodePath != "" {
			args = append(args, "--code", component.CodePath)
		}
		if err := c.postSwapRunner(ctx, execPath, root, args...); err != nil {
			result.Status = "failed"
			result.Error = err.Error()
			_, _ = fmt.Fprintf(
				stdio.Stderr,
				"update: managed %s notification component repair failed (non-fatal): %v\n",
				component.Channel,
				err,
			)
		}
		results = append(results, result)
	}
	return results
}

// printPostUpdateDigest execs the just-swapped NEW binary's own `adapt`
// (never an in-process render — internal/release must not import
// internal/notes, and this is the exact idiom SelfCheckVersion's
// injectable Runner already establishes) and prints its output under a
// header. Skipped entirely (never printed, never an error) when FromVersion
// does not parse as a real version (a dev/empty build stamp — the same
// precondition this function has always used to decide whether a digest is
// worth asking for at all), the runner could not execute the child AT ALL,
// or its output is empty/whitespace-only — a missing digest is not a
// failure of the update that already succeeded.
//
// P13 (answers-that-hold-2026-08): this used to run `whatsnew --since
// <FromVersion>` — the version this UPDATE replaced, the WRONG clock for a
// repository that skipped adaptation across more than one hop (spec 13
// §"the two clocks"). `adapt` reads its own baseline from the swapped
// binary's OWN read of `.a2a/config.yaml`'s `adapted_through` — the
// REPOSITORY's clock — so no argument here can express it; only the verb
// changes, not the exec mechanism.
//
// `adapt` EXITS NON-ZERO EXACTLY WHEN OBLIGATIONS REMAIN (P13 AC-9) — the
// common case right after an update, and the moment this digest matters
// most. `whatsnew` (the verb this replaced) always exited 0, so the old
// "any error means skip" rule silently discarded the one output this
// command exists to show. release.Runner's real implementation is
// `exec.Cmd.Output()`, which still returns stdout on a non-zero exit
// wrapped in a *exec.ExitError — so ONLY a *exec.ExitError with adapt's own
// documented exit codes (0 = nothing pending, 1 = obligations remain) is
// treated as "the child ran"; a usage error (2), an unrecognised error
// shape, or the child failing to start at all (a stale or missing binary)
// still suppresses the digest exactly as before.
func (c *UpdateCommand) printPostUpdateDigest(ctx context.Context, execPath string, res release.ApplyResult, stdio IO) {
	if _, err := version.OlderThan(res.FromVersion, res.FromVersion); err != nil {
		return
	}
	run := c.whatsnewRunner
	if run == nil {
		run = release.DefaultRunner
	}
	out, err := run(ctx, execPath, "adapt")
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || (exitErr.ExitCode() != 0 && exitErr.ExitCode() != 1) {
			return
		}
	}
	if strings.TrimSpace(out) == "" {
		return
	}
	_, _ = fmt.Fprintln(stdio.Stdout, "\n── what changed ──")
	_, _ = fmt.Fprint(stdio.Stdout, out)
}

// refreshInstalledSkill best-effort refreshes the copy of the skill a repository
// asked to keep (skill_dir) by EXEC'ING the just-swapped NEW binary's own
// `skill install --refresh` in projectRoot — never renders from this (old)
// process's own embed, so the tree that lands and the version stamped on it are
// both decided by exactly one process (P4, judge-the-thing-2026-08 spec 04).
// --refresh keeps the rest of the repository as it is: a new binary does not
// adapt a repository. The machine's own skill needs nothing here, since the new
// binary refreshes it on its first verb. Never creates a new install (the
// ownership gate below stays in THIS process, before any exec), and never fails
// the already-succeeded update on any error.
//
// The human confirmation line is printed ONLY after the child exits 0 —
// there is no path on which this process announces a refresh it did not
// observe succeed — and is suppressed in --json mode (jsonMode), matching
// the digest's own JSON-clean-stdout convention. A refresh failure warns to
// stderr regardless of jsonMode and names the remedy: `a2a skill install
// --force` is safe to recommend here specifically, because the ownership
// gate just verified the target was a2ahub-owned before this command
// touched it.
func (c *UpdateCommand) refreshInstalledSkill(ctx context.Context, execPath string, res release.ApplyResult, stdio IO, jsonMode bool) {
	if c.projectRoot == "" || c.postSwapRunner == nil {
		return
	}
	cfg, _ := c.loadProjectConfig(c.projectConfigPath)
	rel, err := space.NormalizeSkillDir(cfg.SkillDir)
	if err != nil || rel == "" {
		return
	}
	if state, err := surface.Inspect(c.projectRoot, rel); err != nil || !state.Owned {
		return
	}
	if err := c.postSwapRunner(ctx, execPath, c.projectRoot, "skill", "install", "--refresh"); err != nil {
		_, _ = fmt.Fprintf(stdio.Stderr,
			"update: skill refresh failed (non-fatal): %v — %s was verified a2ahub-owned before this ran; if it now refuses, run `a2a skill install --force`\n",
			err, rel)
		return
	}
	if !jsonMode {
		_, _ = fmt.Fprintf(stdio.Stdout, "a2a: refreshed skill install (%s -> v%s)\n", rel, res.ToVersion)
	}
}

// computeFloor computes the T1 step-1 floor: the MAX min_binary_version
// across every connected space's manifest (mirror read, same source
// doctorCheckVersions uses), and the id of the space that pins it. A space
// with no configured entry, an unreadable mirror, an unparseable manifest,
// or an empty min_binary_version is skipped (best-effort) rather than
// failing the whole computation — the floor is advisory except for
// BelowFloor, per this phase's brief. No spaces, or nothing usable, returns
// ("", "") — no floor constraint.
func (c *UpdateCommand) computeFloor(cfg space.ProjectConfig, machine space.MachineConfig) (floor, floorSpace string) {
	for _, ref := range cfg.Spaces {
		dir := c.resolveMirror(c.projectRoot, ref, machine)
		raw, err := c.readFile(filepath.Join(dir, "space.yaml"))
		if err != nil {
			continue
		}
		manifest, err := space.ParseManifest(raw)
		if err != nil || manifest.MinBinaryVersion == "" {
			continue
		}
		if floor == "" {
			floor, floorSpace = manifest.MinBinaryVersion, ref.ID
			continue
		}
		older, err := version.OlderThan(floor, manifest.MinBinaryVersion)
		if err != nil {
			continue
		}
		if older {
			floor, floorSpace = manifest.MinBinaryVersion, ref.ID
		}
	}
	return floor, floorSpace
}

// defaultUpdateResolveExec resolves the running binary's real path (the
// Swap target, spec 19 T1 step 2): os.Executable then filepath.EvalSymlinks
// so a symlinked install (e.g. a Homebrew shim) resolves to the real file
// Swap must rename over.
func defaultUpdateResolveExec() (string, error) {
	p, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(p)
}

// defaultUpdateIsTTY reports whether stdout is a character device (a real
// terminal, not a pipe/redirect) — the consent gate's TTY check (spec 19
// T1 `--yes` row).
func defaultUpdateIsTTY() bool {
	fi, err := os.Stdout.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

// defaultUpdateConfirm prints prompt to stderr and reads one line from
// stdio.Stdin, returning true for "y"/"yes" (case-insensitive), false for
// anything else (including read errors/EOF — a safe default, D-021: no
// confirmation read as no consent).
// encodeUpdateJSON writes one update result as indented JSON to stdout,
// for both the local-build answer and the release-check answer.
func encodeUpdateJSON(stdio IO, v updateJSON) int {
	enc := json.NewEncoder(stdio.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		_, _ = fmt.Fprintf(stdio.Stderr, "update: cannot encode JSON output: %v\n", err)
		return 1
	}
	return 0
}

func defaultUpdateConfirm(prompt string, stdio IO) bool {
	_, _ = fmt.Fprint(stdio.Stderr, prompt)
	line, _ := bufio.NewReader(stdio.Stdin).ReadString('\n')
	line = strings.ToLower(strings.TrimSpace(line))
	return line == "y" || line == "yes"
}

var _ Command = (*UpdateCommand)(nil)
