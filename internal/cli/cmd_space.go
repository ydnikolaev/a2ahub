// `a2a space init` — self-service space scaffolding (spec 33 §12) —
// `a2a space update` — template-drift migration (spec 35) — and, for a space
// that lives on this machine (local-space-2026-10 spec 03), `a2a space init
// --local` and `a2a space join`. This file's
// only package-level symbols are SpaceCommand + its NewSpaceCommand
// constructor plus file-private, uniquely-named helpers (space* prefix) —
// no shared helper, no package var, matching cmd_contract.go's own
// Placement convention for this package.
package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/ydnikolaev/a2ahub/internal/artifact"
	"github.com/ydnikolaev/a2ahub/internal/contract"
	"github.com/ydnikolaev/a2ahub/internal/fold"
	"github.com/ydnikolaev/a2ahub/internal/host"
	"github.com/ydnikolaev/a2ahub/internal/space"
	"github.com/ydnikolaev/a2ahub/internal/validate"
	"github.com/ydnikolaev/a2ahub/internal/version"
)

// SpaceCommand implements `a2a space <init|update|join|set|delete>` (mirrors the
// `contract` group's dispatch shape, cmd_contract.go).
type SpaceCommand struct {
	// TemplateFiles is the embedded space-template/ tree (spacetemplate.Files,
	// DI'd from wire.go — this package never imports space-template
	// directly, keeping the layering rule "internal/cli must not reach
	// outside its layer" intact; the lead's wiring supplies the concrete
	// fs.FS).
	TemplateFiles fs.FS
	// Version is this binary's own version stamp (ldflags main.version,
	// DI'd from wire.go — mirrors DoctorCommand.binaryVersion/InitCommand.Version).
	// A `go build` with no ldflags yields "dev", which spaceCleanVersion
	// refuses (fail closed — see runInit's version guard).
	Version string

	// writeFile/mkdirAll are DI seams (rails, mirrors InitCommand's own
	// writeFile convention) so a future test can simulate a write failure
	// without a real unwritable path. NewSpaceCommand defaults both to the
	// real os operations.
	writeFile func(path string, data []byte, perm os.FileMode) error
	mkdirAll  func(path string, perm os.FileMode) error

	// --- `space update`-only DI (spec 35) -----------------------------
	//
	// All six are nil-able ("nil means not wired", this package's DI
	// convention): `a2a space init` never reads any of them, so it keeps
	// working when every one is left zero (TestSpaceCommandStructLiteralWorks
	// proves this for TemplateFiles/Version already; the same holds for
	// these). `a2a space update` refuses cleanly (spaceUpdateWired) rather
	// than nil-panicking when any is unwired. The LEAD wires all six in
	// cmd/a2a — this package never resolves a "connected space" itself.

	// Funnel is the write-funnel seam (submitFunnel, cmd_submit.go) — reused
	// as-is, no second funnel entry point.
	Funnel submitFunnel
	// LandFunnelFor opens the write funnel whose host authors a local land as
	// the given system. `rename-system` asks for the NEW id's: the land carries
	// the rewrite of the participant's `local:<old>` owner to `local:<new>`, and
	// V3 maps a land's author through the owners of the manifest that land
	// carries, so a land authored as the old id would be refused as unmapped.
	// Nil keeps Funnel, which is what a test double and a host that does not
	// author lands by system want.
	LandFunnelFor func(system string) (SpaceSubmitFunnel, error)
	// MirrorDir is the connected space's local mirror clone working
	// directory (same role as SubmitCommand.mirrorDir).
	MirrorDir string
	// SpaceID is the connected space's id — both the `--space` flag's
	// expected value and the substitution target for space.yaml's sentinel
	// (space init reuses spaceApplySubstitutions, which needs a space id;
	// update's mirror already carries a real one, so this is used only to
	// validate `--space`, never to rewrite the id).
	SpaceID string
	// OwnSystem is this project's configured own system id (§7.4) — the
	// authoring system for the branch name; the section guard for the
	// infrastructure paths this command writes is satisfied via
	// AllowSpaceInfrastructure, not via section membership.
	OwnSystem string
	// HostCfg carries the push/PR target and commit authorship (same shape
	// SubmitCommand uses).
	HostCfg SubmitHostConfig
	// Scopes probes what the write credential is actually allowed to do.
	// Nil disables the check (an `init`-only construction, or a test that
	// does not care) — the command then behaves exactly as before.
	Scopes spaceScopeChecker

	// AwaitPR polls the pull request this command opened until it merges and
	// then refreshes the local mirror — `--wait`'s entire implementation, and
	// deliberately NOT a second poller: the lead wires it to the same
	// space.Awaiter `a2a await` uses, whose state machine already refuses a
	// PR that closes without merging and one whose required check fails.
	//
	// Nil-able, like the six above: `--wait` then REFUSES by name rather than
	// silently behaving as though the flag were absent. A flag that is
	// accepted and ignored is worse than one that does not exist.
	AwaitPR func(ctx context.Context, branch string) (space.AwaitResult, error)

	// readFile is a DI seam (mirrors writeFile/mkdirAll's own convention)
	// so a test can simulate the mirror's on-disk content without a real
	// filesystem. NewSpaceCommand defaults it to os.ReadFile.
	readFile func(path string) ([]byte, error)

	// --- local-space DI (local-space-2026-10 spec 03) -----------------
	//
	// All nil/zero-able, like everything above: a command built without them
	// behaves exactly as it did before `--local` existed, and each local verb
	// refuses by name (never nil-panics) when the field it needs is unwired.

	// DataRoot is the machine data root (`$HOME/.local/share/a2a`), injected
	// from cmd/a2a where it is defined once. This package never reads the
	// home directory itself. `space init --local` with no `--dir` creates
	// the space at <DataRoot>/spaces/<space-id>.git.
	DataRoot string
	// Engine validates the seeded manifest of a new local space before it is
	// committed (`*validate.Engine` satisfies it). Nil refuses `--local`.
	Engine spaceManifestValidator
	// Open resolves a locator to the host that serves it. `space init --local`
	// uses it to read whether an existing repository is already marked as a
	// local space (a declared OnThisMachine); nil reads as "not marked".
	Open host.Opener
	// Caps is the connected space's declared host capabilities, set by the
	// wiring from the host it opened for `update` and `join`. The zero value
	// declares nothing, so `join` (which needs OwnerIdentitySelfAsserted)
	// refuses on an unwired command and `update` keeps its GitHub behaviour.
	Caps host.Capabilities
	// Now is the clock `join` stamps `joined:` with; nil means time.Now. A
	// seam so a test can assert the exact manifest bytes.
	Now func() time.Time
	// Disconnect is the caller's project connection, which `delete` reads and,
	// with --approve, removes through the very steps `a2a disconnect` runs.
	// Nil refuses `delete` by name.
	Disconnect spaceDisconnector

	// --- `space rename` DI (devkit-asks-2026-11 P5) --------------------
	//
	// All zero-able: a command built without them refuses nothing it used to
	// accept, and `rename` skips the step each one feeds (it never nil-panics).

	// ProjectConfigPath is this project's `.a2a/config.yaml`. `rename` reads it
	// to refuse an id another connected space already holds, and rewrites its
	// entry for the renamed space once the rename has landed.
	ProjectConfigPath string
	// MachineConfigPath is the machine config, read only by `rename --dry-run`
	// to name the credential entries keyed by the old id.
	MachineConfigPath string
	// CacheDir is the project's `.a2a/cache`, where the renamed space's pending
	// markers and read projection live.
	CacheDir string
	// LookupEnv reports whether an environment variable is set (os.LookupEnv,
	// DI'd from cmd/a2a: this package never reads the environment itself). Nil
	// reads as "not set". `rename --dry-run` uses it for the name — never the
	// value — of the old id's credential variable.
	LookupEnv func(name string) (string, bool)

	// Artifacts is the cache's passive read model, which `rename-system
	// --dry-run` lists the artifacts naming the old id from (devkit-asks-2026-11
	// P6). Nil-able: the dry run then says the artifacts could not be read
	// rather than reporting none.
	Artifacts spaceArtifactReader
	// ArtifactsErr is why Artifacts is nil when the wiring tried to build it and
	// could not; the dry run prints it rather than reporting an empty list.
	ArtifactsErr error
}

// spaceManifestValidator is this file's consumer-side seam over the manifest
// validator (rails ISP/DI); *validate.Engine satisfies it structurally.
type spaceManifestValidator interface {
	ValidateManifest(raw []byte) (validate.Result, error)
}

// SpaceSubmitFunnel is the write-funnel seam `LandFunnelFor` hands back: the one
// method the space verbs submit through (satisfied by *space.WriteFunnel).
type SpaceSubmitFunnel interface {
	Submit(ctx context.Context, req space.SubmitRequest) (space.WriteResult, error)
}

// NewSpaceCommand constructs the space command. templateFiles is the
// embedded space-template/ tree; version is this build's own version stamp.
func NewSpaceCommand(templateFiles fs.FS, version string) *SpaceCommand {
	return &SpaceCommand{
		TemplateFiles: templateFiles,
		Version:       version,
		writeFile:     os.WriteFile,
		mkdirAll:      os.MkdirAll,
		readFile:      os.ReadFile,
	}
}

// Name implements cli.Command.
func (c *SpaceCommand) Name() string { return "space" }

// Synopsis implements cli.Command.
func (c *SpaceCommand) Synopsis() string {
	return "space scaffolding: init <space-id> [--local] [--gates <confirm|autonomous>] [--flow <full|express>] [--dir <path>] | update [--space <id>] [--dry-run|--check] [--wait] [--approve] | join [--space <id>] [--approve] [--json] | set <gates|flow> <value> [--space <id>] [--approve] | leave <system> [--space <id>] [--approve] | rename <new-id> [--space <id>] [--dry-run] [--approve] | rename-system <old> <new> [--space <id>] [--dry-run] [--approve] | delete --local <space-id> [--dir <path>] [--approve] — write/migrate a space tree from the embedded template, or create a local space, join it, set its policy, offboard a participant, rename a local space, rename one of its participants and delete it"
}

// Run implements cli.Command.
func (c *SpaceCommand) Run(ctx context.Context, args []string, stdio IO) int {
	if len(args) == 0 {
		_, _ = fmt.Fprintln(stdio.Stderr, "usage: a2a space <init|update|join|set|leave|rename|rename-system|delete> ...")
		_, _ = fmt.Fprintln(stdio.Stderr, workflowLine("loop-contract-change"))
		return 2
	}
	sub, rest := args[0], args[1:]
	if IsHelpArg(sub) {
		_, _ = fmt.Fprintln(stdio.Stdout, "usage: a2a space <init|update|join|set|leave|rename|rename-system|delete> ...")
		for _, s := range SpaceSubcommands() {
			_, _ = fmt.Fprintf(stdio.Stdout, "  %-14s %s\n", s.Name, s.Synopsis)
		}
		return 0
	}
	switch sub {
	case "init":
		return c.runInit(ctx, rest, stdio)
	case "update":
		return c.runUpdate(ctx, rest, stdio)
	case "join":
		return c.runJoin(ctx, rest, stdio)
	case "set":
		return c.runSet(ctx, rest, stdio)
	case "leave":
		return c.runLeave(ctx, rest, stdio)
	case "rename":
		return c.runRename(ctx, rest, stdio)
	case "rename-system":
		return c.runRenameSystem(ctx, rest, stdio)
	case "delete":
		return c.runDelete(ctx, rest, stdio)
	default:
		_, _ = fmt.Fprintf(stdio.Stderr, "space: unknown subcommand %q\n", sub)
		return 2
	}
}

var _ Command = (*SpaceCommand)(nil)

// SpaceSubcommand describes one `a2a space <sub>` sub-verb for external
// surface enumeration.
type SpaceSubcommand struct {
	Name     string // e.g. "init"
	Synopsis string
}

// SpaceSubcommands is the SSOT list of the `a2a space` family's sub-verbs
// for surface enumeration — mirrors ContractSubcommands' own role (the P14
// CLI/MCP parity check and the P13 command-catalog projection read that
// one; a future wiring of `space` into either surface should read this one
// the same way). The space sub-verbs are dispatched by the bare switch in
// SpaceCommand.Run (not registered as individual cli.Command values), so
// this list is their only machine-enumerable home. KEEP IN SYNC with that
// switch.
func SpaceSubcommands() []SpaceSubcommand {
	return []SpaceSubcommand{
		{Name: "init", Synopsis: "scaffold a new space repo tree from the embedded template"},
		{Name: "update", Synopsis: "diff the connected space's scaffolding against the embedded template and open a PR (spec 35)"},
		{Name: "join", Synopsis: "add this project's system to a connected local space as an active participant, in one validated write"},
		{Name: "set", Synopsis: "set the space's gates or flow policy in space.yaml, in one validated write (a manifest change, so it needs --approve in a confirm space)"},
		{Name: "leave", Synopsis: "offboard a participant: set its manifest status to left, in one validated write (its section stays, read-only; `a2a submit` refuses a new request addressed to it)"},
		{Name: "rename", Synopsis: "rename a local space: space.yaml takes the new id and keeps the old one in previous_ids, in one validated write; every member updates its config with `a2a sync`, and no artifact or event is rewritten (--dry-run lists everything it touches and changes nothing)"},
		{Name: "rename-system", Synopsis: "rename a participant of a local space, run from that system's own repository: space.yaml gives it the new id and section and keeps the old id in its previous_ids, in one validated write; no artifact or event is rewritten (--dry-run lists everything it touches and changes nothing)"},
		{Name: "delete", Synopsis: "delete a local space this machine holds (--local): shows its commits and other participants first, removes the repository only with --approve, and disconnects this project from it"},
	}
}

// runInit implements `a2a space init <space-id> [--local] [--dir <path>]`
// (spec 33 §12; `--local` is local-space-2026-10 spec 03 §T1.1). Exit codes:
// 2 = usage error; 1 = version guard / non-empty target / write failure;
// 0 = success.
func (c *SpaceCommand) runInit(ctx context.Context, args []string, stdio IO) int {
	// The space-id is lifted out BEFORE flag.Parse, so both orders work —
	// Go's flag package stops at the first non-flag token, which would
	// otherwise make `init <space-id> --dir <path>` silently leave --dir
	// unparsed (the same guard runAdopt documents for its own id arg,
	// cmd_contract.go).
	fset := flag.NewFlagSet("space init", flag.ContinueOnError)
	fset.SetOutput(stdio.Stderr)
	dirFlag := fset.String("dir", "", "target directory (default ./<space-id>; with --local, <data-root>/spaces/<space-id>.git)")
	localFlag := fset.Bool("local", false, "create a local space: a bare repository on this machine with a land guard, instead of a tree to push to GitHub")
	gatesFlag := fset.String("gates", spaceInitDefaultGates, "with --local: who approves a gated write: confirm (an explicit --approve) or autonomous (no stop)")
	flowFlag := fset.String("flow", spaceInitDefaultFlow, "with --local: the write loop the space declares: full or express")

	var spaceID string
	rest := args
	if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
		spaceID, rest = args[0], args[1:]
	}
	if err := fset.Parse(rest); err != nil {
		return 2
	}
	if spaceID == "" && fset.NArg() == 1 {
		spaceID = fset.Arg(0)
	}
	if spaceID == "" || fset.NArg() > 1 {
		_, _ = fmt.Fprintln(stdio.Stderr, "usage: a2a space init <space-id> [--local] [--gates <confirm|autonomous>] [--flow <full|express>] [--dir <path>]")
		return 2
	}
	if !*localFlag {
		// A policy flag on a tree that is pushed to GitHub would be accepted and
		// ignored, and an ignored flag reads as a choice made.
		var stray []string
		fset.Visit(func(f *flag.Flag) {
			if f.Name == "gates" || f.Name == "flow" {
				stray = append(stray, "--"+f.Name)
			}
		})
		if len(stray) > 0 {
			_, _ = fmt.Fprintf(stdio.Stderr, "space init: %s only applies with --local: the GitHub tree keeps the template's policy lines, change them in space.yaml before pushing\n", strings.Join(stray, " and "))
			return 2
		}
	}
	// D8 (no-silent-yes-2026-08/P3 stage 2, spec 03 §8 AC 6/14): the
	// renamed sentinel now matches the id grammar's own ordinary
	// [a-z0-9]+(-[a-z0-9]+)* branch, so bytes.ReplaceAll in
	// spaceApplySubstitutions can no longer distinguish "the caller typed
	// the template's own placeholder" from "the caller genuinely wants a
	// space named that" — a scaffold built from spaceID ==
	// spaceIDSentinel would write a schema-VALID space.yaml that still
	// carries the scaffolding sentinel as its literal `space:` value.
	// Refuse it here, before any file is written, rather than emit a
	// template that only LOOKS like a real space.
	if spaceID == string(spaceIDSentinel) {
		_, _ = fmt.Fprintf(stdio.Stderr, "space init: refusing to scaffold — %q is the template's own scaffolding sentinel, not a real space id\n", spaceID)
		return 1
	}
	if *localFlag {
		return c.runInitLocal(ctx, spaceID, *dirFlag, *gatesFlag, *flowFlag, stdio)
	}
	target := *dirFlag
	if target == "" {
		target = "./" + spaceID
	}

	// Version guard (fail closed): a dev build (or any non-clean semver)
	// must not scaffold a pin to a nonexistent release tag.
	cleanVersion, err := spaceCleanVersion(c.Version)
	if err != nil {
		_, _ = fmt.Fprintf(stdio.Stderr, "space init: refusing to scaffold — %v\n", err)
		return 1
	}

	if nonEmpty, err := spaceDirNonEmpty(target); err != nil {
		_, _ = fmt.Fprintf(stdio.Stderr, "space init: cannot inspect %s: %v\n", target, err)
		return 1
	} else if nonEmpty {
		_, _ = fmt.Fprintf(stdio.Stderr, "space init: %s already exists and is not empty — remove it or pass a different --dir\n", target)
		return 1
	}

	written, err := c.spaceScaffold(target, spaceID, cleanVersion)
	if err != nil {
		_, _ = fmt.Fprintf(stdio.Stderr, "space init: %v\n", err)
		return 1
	}

	_, _ = fmt.Fprintf(stdio.Stdout, "space init: wrote %d files to %s\n", written, target)
	// The residual steps are printed IN ORDER. This tree declares
	// `validation: local`: the binary judges and lands each write, so there is no
	// required check, no auto-merge and no protection to arm, on any GitHub plan.
	_, _ = fmt.Fprintln(stdio.Stdout, "space init: remaining steps, IN THIS ORDER:")
	_, _ = fmt.Fprintln(stdio.Stdout, "  1. delete README.md from this tree — it documents the TEMPLATE, not your space")
	_, _ = fmt.Fprintln(stdio.Stdout, "  2. create the space repo on GitHub, EMPTY (no README, no license); a Free account works")
	_, _ = fmt.Fprintln(stdio.Stdout, "  3. git init -b main && git add -A && git commit && git remote add origin <url> && git push -u origin main")
	_, _ = fmt.Fprintln(stdio.Stdout, "  4. leave main unprotected: this space declares `validation: local`, so each a2a binary judges a write and pushes it to main")
	_, _ = fmt.Fprintln(stdio.Stdout, "  5. for each participant: add them as a collaborator with write access, add them to space.yaml with their GitHub login as owner, scaffold their section")
	_, _ = fmt.Fprintln(stdio.Stdout, "     CODEOWNERS is not enforced in this mode; its placeholders can stay")
	_, _ = fmt.Fprintln(stdio.Stdout, "")
	_, _ = fmt.Fprintln(stdio.Stdout, "space init: then verify from a participant's checkout — `a2a connect <url>` and `a2a doctor`.")
	return 0
}

// spaceDirNonEmpty reports whether target exists and contains at least one
// entry. A target that does not exist at all is reported as empty (nil
// error) — scaffolding creates it.
func spaceDirNonEmpty(target string) (bool, error) {
	entries, err := os.ReadDir(target)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	return len(entries) > 0, nil
}

// spaceVersionPattern matches a clean "vX.Y.Z" or "X.Y.Z" version string —
// the shape a release tag actually resolves to. Anything else (a "dev"
// build, a pre-release suffix, a bare major) fails closed.
var spaceVersionPattern = regexp.MustCompile(`^v?([0-9]+\.[0-9]+\.[0-9]+)$`)

// spaceCleanVersion validates raw against spaceVersionPattern and returns
// it WITHOUT a leading "v" (the form space.yaml's min_binary_version and
// the caller `uses:` ref's suffix both need). A non-matching input (e.g.
// "dev", the no-ldflags default) is refused — a dev build must not
// scaffold a pin to a release tag that does not exist.
func spaceCleanVersion(raw string) (string, error) {
	m := spaceVersionPattern.FindStringSubmatch(raw)
	if m == nil {
		return "", fmt.Errorf("binary version %q is not a release version (vX.Y.Z) — build a tagged release, not a dev build, before scaffolding a space", raw)
	}
	return m[1], nil
}

// spaceIDSentinel is the space.yaml placeholder `a2a space init` replaces
// with the given space id.
//
// no-silent-yes-2026-08/P3 stage 2 (D8, spec 03 §8 AC 14): RENAMED to the
// conforming "replace-with-space-id" from an OLD, screaming-snake-case
// spelling (this file's own git history carries the prior byte value; it
// is deliberately not quoted here — this stage's own acceptance check
// greps for it, under this directory, expecting NOTHING).
// schemas/manifest/v1/space.schema.json:14's own description explains why
// the old spelling needed a dedicated alternation in the frozen id
// pattern: that file's authoring scope did not include this one, so
// renaming the sentinel to a conforming value was not an option from
// there. D8 overrides that from the side that DOES own this file: the
// renamed value matches the pattern's ordinary SECOND branch
// ([a-z0-9]+(-[a-z0-9]+)*) like any real space id, so the frozen schema
// needs no value-level exemption at all — the alternation's FIRST branch
// stays in the frozen bytes (git diff schemas/manifest/v1/space.schema.json
// is EMPTY, AC 14) but is no longer load-bearing: nothing in the product
// depends on it any more.
//
// Renaming the SPELLING changes NO environment variable name — verified,
// not assumed: internal/space.CredentialEnvVar (credential.go:31) maps
// every `-` to `_` before uppercasing, so the old and new spellings both
// render to the identical "A2A_TOKEN_" + the uppercased, underscored
// sentinel.
var spaceIDSentinel = []byte("replace-with-space-id")

// spaceMinVersionPattern targets space.yaml's `min_binary_version: <ver>`
// value (whatever the template currently bakes in), leaving the rest of the
// line (including its trailing comment) intact.
var spaceMinVersionPattern = regexp.MustCompile(`(min_binary_version:\s*)\S+`)

// spaceWorkflowRefPattern targets the reusable-workflow `uses:` ref's
// version suffix (`a2a-validate-reusable.yml@vX.Y.Z`) in the caller
// workflow — a targeted replace of the token, not the whole line, so
// unrelated workflow content (job names, inputs) is untouched.
var spaceWorkflowRefPattern = regexp.MustCompile(`(a2a-validate-reusable\.yml@)v?[0-9]+\.[0-9]+\.[0-9]+`)

// spaceNotifyWorkflowRefPattern is spaceWorkflowRefPattern's own counterpart
// for the notification caller (space-notify-2026-08 P5, spec 05 "Template
// and adoption") — a SEPARATE pattern rather than widening the validator's
// own, because the two callers pin two DIFFERENT reusable-workflow files and
// a shared regex would rewrite whichever ref happened to match first, the
// exact "wrong neighbour" bug class notes_test.go's own reusableRefDefault
// scopes itself against.
var spaceNotifyWorkflowRefPattern = regexp.MustCompile(`(a2a-notify-reusable\.yml@)v?[0-9]+\.[0-9]+\.[0-9]+`)

// spaceApplySubstitutions rewrites one embedded template file's content per
// its repo-relative path (io/fs slash-separated, matching fs.WalkDir's own
// convention regardless of host OS). CODEOWNERS' `@REPLACE_WITH_ORG/...`
// placeholders are deliberately left untouched — a documented residual
// manual step (spec 33 §12 "Residual manual step"), not a bug.
func spaceApplySubstitutions(path string, data []byte, spaceID, version string) []byte {
	switch path {
	case "space.yaml":
		data = bytes.ReplaceAll(data, spaceIDSentinel, []byte(spaceID))
		data = spaceMinVersionPattern.ReplaceAll(data, []byte("${1}"+version))
	case ".github/workflows/a2a-validate.yml":
		// The RUNNING BINARY's own version, never the version baked into
		// the embedded template — a v0.6.0 binary must not scaffold
		// `@v0.5.0` (spec 33 §12 trap #2).
		data = spaceWorkflowRefPattern.ReplaceAll(data, []byte("${1}v"+version))
	case ".github/workflows/a2a-notify.yml":
		// Same rule, same trap, the notification caller's own ref (spec 05
		// "Template and adoption").
		data = spaceNotifyWorkflowRefPattern.ReplaceAll(data, []byte("${1}v"+version))
	}
	return data
}

// spaceValidationGatesLine is the template's `gates:` line, which the validation
// declaration goes after.
var spaceValidationGatesLine = regexp.MustCompile(`(?m)^gates:.*\n`)

// spaceValidationLine matches an existing top-level `validation:` key.
var spaceValidationLine = regexp.MustCompile(`(?m)^validation:`)

// spaceDeclareLocalValidation adds `validation: local` to a GitHub space's
// manifest. It is applied at init only, never by spaceApplySubstitutions: that
// also serves `space update`, and an existing space keeps the mode it has.
func spaceDeclareLocalValidation(manifest []byte) ([]byte, error) {
	if spaceValidationLine.Match(manifest) {
		return manifest, nil
	}
	at := spaceValidationGatesLine.FindIndex(manifest)
	if at == nil {
		return nil, fmt.Errorf("the embedded space.yaml has no gates line to declare validation after")
	}
	const line = "validation: local                 # this binary judges and lands each write (D-045)\n"
	return append(append(append([]byte(nil), manifest[:at[1]]...), line...), manifest[at[1]:]...), nil
}

// spaceScaffold walks c.TemplateFiles and writes every regular file under
// target except the server-enforcement ones (spaceServerEnforcementPath), applying
// spaceApplySubstitutions per file and declaring `validation: local`. Returns the
// count of files written.
func (c *SpaceCommand) spaceScaffold(target, spaceID, version string) (int, error) {
	// Nil-safe: a caller that builds SpaceCommand as a struct literal
	// (rather than through NewSpaceCommand) still gets working defaults —
	// mirrors the rest of this package's DI convention of "nil means real
	// implementation", never a nil-seam panic.
	writeFile := c.writeFile
	if writeFile == nil {
		writeFile = os.WriteFile
	}
	mkdirAll := c.mkdirAll
	if mkdirAll == nil {
		mkdirAll = os.MkdirAll
	}

	written := 0
	err := fs.WalkDir(c.TemplateFiles, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		data, rerr := fs.ReadFile(c.TemplateFiles, p)
		if rerr != nil {
			return fmt.Errorf("cannot read embedded %s: %w", p, rerr)
		}
		if spaceServerEnforcementPath(p) {
			return nil
		}
		data = spaceApplySubstitutions(p, data, spaceID, version)
		if p == "space.yaml" {
			if data, rerr = spaceDeclareLocalValidation(data); rerr != nil {
				return rerr
			}
		}

		destPath := filepath.Join(target, filepath.FromSlash(p))
		if merr := mkdirAll(filepath.Dir(destPath), 0o755); merr != nil {
			return fmt.Errorf("cannot create directory for %s: %w", destPath, merr)
		}
		if werr := writeFile(destPath, data, 0o644); werr != nil {
			return fmt.Errorf("cannot write %s: %w", destPath, werr)
		}
		written++
		return nil
	})
	if err != nil {
		return written, err
	}
	return written, nil
}

// --- `a2a space update` (spec 35) ---------------------------------------

// spaceScopeChecker is this file's narrow consumer-side seam over the host's
// token-capability probe (rails ISP/DI) — *host.GitHubHost satisfies it
// structurally.
type spaceScopeChecker interface {
	TokenScopes(ctx context.Context, cred host.Credential) (scopes []string, reported bool, err error)
}

// spaceWorkflowScope is the GitHub scope required to create or update a file
// under .github/workflows/. `space update` rewrites the space's CI caller, so
// it needs this; NO other a2a write does — every artifact write is confined to
// the caller's own section by the funnel's guard, and .github/ is reachable
// only through this one command.
const spaceWorkflowScope = "workflow"

// spaceCheckWorkflowScope reports two strings:
//   - refuse: the reason this write MUST be refused (exit 1), or "" if it may proceed.
//   - note: an advisory note for the user (printed to stdout before attempting the write),
//     or "" if there is nothing to warn about.
//
// The distinction matters because fine-grained PATs and App installation tokens do not
// advertise scopes at all (reported=false). Treating that silence as refusal would block
// exactly the most narrowly-scoped credentials a2a wants people to use. Instead, when
// scopes cannot be verified, we proceed but warn the user that GitHub may still refuse
// the push if the permission is missing.
//
// When scopes ARE reported and the credential provably lacks the workflow scope, we
// refuse hard: GitHub will reject it anyway, and the pre-flight prevents the user
// from computing a plan they cannot execute.
func (c *SpaceCommand) spaceCheckWorkflowScope(ctx context.Context) (refuse, note string) {
	if c.Scopes == nil {
		return "", ""
	}
	scopes, reported, err := c.Scopes.TokenScopes(ctx, c.HostCfg.Credential)
	if err != nil {
		return "", ""
	}
	if !reported {
		// Cannot verify scope for fine-grained credential type. Proceed but warn.
		return "", "scope could not be verified for this credential type (fine-grained PAT or GitHub App token does not advertise scopes) — the write may still be refused by GitHub if the token lacks Workflows permission"
	}
	for _, s := range scopes {
		if s == spaceWorkflowScope {
			return "", ""
		}
	}
	// Scopes were reported and do not include workflow. This is a hard refusal.
	//
	// Names the SPECIFIC file(s) this command may write under .github/workflows/
	// (spec 05 "The scope constraint that comes with it"): with a SECOND managed
	// workflow (a2a-notify.yml, space-notify-2026-08 P5) a bare ".github/workflows/"
	// no longer identifies which file the operator is being blocked on, and they
	// may not have asked for either one specifically.
	return "this write updates " + strings.Join(spaceManagedWorkflowPaths(), ", ") + ", which GitHub refuses from a token without the `" + spaceWorkflowScope + "` scope.\n" +
		"  your token reports: " + strings.Join(scopes, ", ") + "\n" +
		"  fix (either one):\n" +
		"    gh auth refresh -h github.com -s " + spaceWorkflowScope + "\n" +
		"    or use a fine-grained PAT scoped to this space with Contents/Pull requests/Workflows: write", ""
}

// spaceManagedWorkflowPaths returns every ".github/workflows/" path this
// command may write, sorted, from spaceUpdateDispositionTable's own managed
// set — a2a-validate.yml today, a2a-notify.yml joining it (spec 05). A single
// SSOT so the scope refusal can never name a file the table itself no longer
// carries.
func spaceManagedWorkflowPaths() []string {
	var paths []string
	for p := range spaceUpdateDispositionTable {
		if hasPathPrefixSpaceWorkflows(p) {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	return paths
}

// hasPathPrefixSpaceWorkflows reports whether p is under .github/workflows/.
func hasPathPrefixSpaceWorkflows(p string) bool {
	return strings.HasPrefix(p, ".github/workflows/")
}

// SpaceInfraNoValidation is the space.SubmitValidator `a2a space update`
// wires — and it deliberately validates nothing.
//
// The V2 submit validator (SubmitValidatorAdapter) parses every non-event,
// non-registry file as an ARTIFACT: frontmatter, envelope, referential
// integrity. `space update` writes no artifacts at all — a CI workflow, a
// dependabot config, CODEOWNERS and a manifest field have no envelope, so
// running that adapter here would reject every legitimate write.
//
// What bounds this write instead is the funnel's own guard: the request
// carries AllowSpaceInfrastructure, so `spaceInfraOK` admits ONLY
// space.yaml / CODEOWNERS / BRANCH-PROTECTION.md / .github/**, and anything
// else is still refused with ErrWrongSection before any git action. The
// space's V3 gate then validates the resulting PR for real. This type is
// named rather than an inline nil so the reason is greppable and a future
// reader cannot mistake it for an oversight.
type SpaceInfraNoValidation struct{}

// ValidateSubmit implements space.SubmitValidator.
func (SpaceInfraNoValidation) ValidateSubmit(context.Context, []space.FileWrite) error { return nil }

// spaceUpdateDisposition classifies how `a2a space update` treats one
// template-relative path when diffing a connected space's scaffolding
// against the embedded template (spec 35 §2 T1; plan 35 "Intake findings"
// §2, the file-disposition model). A naive whole-file diff is destructive:
// a live space's CODEOWNERS carries real teams where the template carries
// `@REPLACE_WITH_ORG/...`, and its space.yaml carries real participants
// where the template carries a skeleton — a whole-file diff would propose
// reverting both, and would never converge (breaking AC-950.4's idempotent
// no-op).
type spaceUpdateDisposition int

const (
	// spaceDispositionManaged: the template owns the WHOLE file — always
	// overwritten with the substituted template content, whether or not it
	// already exists in the space.
	spaceDispositionManaged spaceUpdateDisposition = iota
	// spaceDispositionSeeded: the template owns only the file's EXISTENCE —
	// created if absent, but NEVER overwritten once present (its content is
	// the space's own — e.g. real CODEOWNERS teams). Drift from the
	// template is reported as an advisory note only.
	spaceDispositionSeeded
	// spaceDispositionFieldManaged: the template owns ONE named field
	// inside an otherwise space-owned file — only that field is rewritten
	// (via the exact regex `space init` already uses), every other byte of
	// the space's own file is left untouched.
	spaceDispositionFieldManaged
)

// spaceUpdateDispositionTable is the single package-level SSOT for every
// template path this command special-cases (plan 35 "Intake findings" §2).
// A template path NOT listed here defaults to spaceDispositionManaged when
// it is ABSENT from the space (a new template file — e.g. a new file under
// .github/ — propagates automatically, no code change required, AC-951.1)
// and is left untouched when it already exists in the space (an existing,
// unlisted file is presumed space-owned/customized — this command only
// knows how to safely reconcile the three dispositions below; see
// spaceComputeUpdatePlan's own "default" branch for exactly how that
// distinction is applied).
var spaceUpdateDispositionTable = map[string]spaceUpdateDisposition{
	".github/workflows/a2a-validate.yml": spaceDispositionManaged,
	// a2a-notify.yml IS listed, deliberately, even though the "unlisted
	// path" default branch already ADDS it automatically on the first
	// `space update` a space that lacks it runs (spec 05's own AC-951.1
	// path, spaceComputeUpdatePlanFor's "default" branch: unlisted+absent
	// -> propagate). That default branch's OTHER half is what forces this
	// row: "unlisted+PRESENT -> never touched again" (see this table's own
	// doc comment above). Dependabot bumps an ADOPTED caller's own `uses:`
	// TAG per space, but it does not rewrite the file's SHAPE — a future
	// structural edit to this caller (a new `with:` input, a renamed
	// trigger) would silently stop reaching every space that already
	// adopted it, the exact drift `spaceDispositionManaged` exists to
	// close for a2a-validate.yml. Verified empirically before writing this
	// row (see this phase's own disposition_decision), not assumed from
	// the spec.
	".github/workflows/a2a-notify.yml": spaceDispositionManaged,
	".github/dependabot.yml":           spaceDispositionManaged,
	"BRANCH-PROTECTION.md":             spaceDispositionManaged,
	"CODEOWNERS":                       spaceDispositionSeeded,
	"space.yaml":                       spaceDispositionFieldManaged,
}

// spaceSeededAlternates lists the OTHER locations a seeded file may legitimately
// occupy in a space. The list for CODEOWNERS is GitHub's own resolution order
// (.github/, repo root, docs/) — a space with any one of them has a CODEOWNERS,
// whatever path the template ships.
var spaceSeededAlternates = map[string][]string{
	"CODEOWNERS": {".github/CODEOWNERS", "docs/CODEOWNERS"},
}

// spaceSeededElsewhereIn reports whether a seeded template path is already
// satisfied at one of its alternate locations in mirrorDir. Package-level
// (not a *SpaceCommand method) so spaceComputeUpdatePlanFor — the shared
// drift computation `space update` and `doctor`'s scaffolding-current row
// both call — needs no *SpaceCommand receiver to use it.
func spaceSeededElsewhereIn(mirrorDir, templatePath string, readFile func(string) ([]byte, error)) (string, bool) {
	for _, alt := range spaceSeededAlternates[templatePath] {
		if _, err := readFile(filepath.Join(mirrorDir, filepath.FromSlash(alt))); err == nil {
			return alt, true
		}
	}
	return "", false
}

// spaceUpdatePlan is the diff spaceComputeUpdatePlan produces: writes is the
// exact SubmitRequest.Files payload a non-dry-run submits; summary is the
// human-readable line per pending write; drift is advisory-only lines
// (seeded files that exist but no longer match the template — never
// written).
type spaceUpdatePlan struct {
	writes  []space.FileWrite
	summary []string
	drift   []string
	// currentFloor is the space's OWN min_binary_version as the mirror
	// carries it right now (before this update). It is what the funnel's
	// CC-085 guard must be given — the floor this write has to clear is the
	// one in force, not the one the update may be about to raise.
	currentFloor string
	// skipped lists template paths this command structurally cannot carry
	// (not space infrastructure — e.g. the template's own README.md). They
	// are REPORTED rather than silently dropped: a maintainer adding such a
	// file to the template needs to learn that `space update` will not
	// propagate it, instead of assuming it did.
	skipped []string
}

// spaceMinVersionValuePattern captures space.yaml's min_binary_version
// VALUE (spaceMinVersionPattern next to it captures only the key, for
// replacement). Tolerates the quoted form the schema also permits.
var spaceMinVersionValuePattern = regexp.MustCompile(`min_binary_version:\s*"?([0-9]+\.[0-9]+\.[0-9]+)"?`)

// spaceMinVersionValue extracts space.yaml's declared min_binary_version.
func spaceMinVersionValue(spaceYAML []byte) (string, bool) {
	m := spaceMinVersionValuePattern.FindSubmatch(spaceYAML)
	if m == nil {
		return "", false
	}
	return string(m[1]), true
}

// spaceUpdateFloor decides what a space's min_binary_version becomes on an
// update, and it is deliberately NOT "this binary's version".
//
// Two properties make that the wrong source. (1) The floor is a FLEET
// policy, not scaffolding: raising it refuses every other participant whose
// binary is older (CC-085), so one participant running `space update` with a
// fresh build would lock out the rest as a side effect of a convenience
// command. (2) Convergence: with the running binary as the source, two
// participants on different builds produce different space.yaml content and
// fight forever — AC-950.4's "re-running is a no-op" would hold only per
// binary version, which is not idempotence.
//
// The TEMPLATE's own declared floor is the SSOT (that is what "template
// drift" means, and it is the axis P33 deliberately kept separate from the
// caller's `@vX.Y.Z` ref). And the move is MONOTONE: a space already at or
// above the template's floor keeps its own — converging downward would
// weaken a guard, which no drift-sync should ever do silently.
func spaceUpdateFloor(current, templateFloor string) (next string, changed bool, err error) {
	older, err := version.OlderThan(current, templateFloor)
	if err != nil {
		return "", false, fmt.Errorf("cannot compare min_binary_version %q with the template's %q: %w", current, templateFloor, err)
	}
	if !older {
		return current, false, nil
	}
	return templateFloor, true, nil
}

// spaceComputeUpdatePlan walks c.TemplateFiles, applies spaceApplySubstitutions
// per file (spaceID/version — same substitution engine `space init` uses),
// and reconciles each path's disposition against the mirror's current
// content (read via c.readFile, DI-seamed so tests never touch a real
// filesystem). It performs NO write — pure diff, safe to call for
// --dry-run and for a real run alike.
//
// A thin wrapper over spaceComputeUpdatePlanFor — the package-level function
// doctor's "space scaffolding current" row (cmd_doctor.go) ALSO calls, so
// the two commands can never disagree about "is this space behind" (spec 35
// §9's precedent: space.IsInfrastructurePath is the one owner for the
// funnel/planner agreement; this is the same move for the drift diff
// itself). This wrapper's own behaviour is unchanged — same inputs, same
// readFile default, same output — the lift is byte-identical.
func (c *SpaceCommand) spaceComputeUpdatePlan(spaceID, version string) (spaceUpdatePlan, error) {
	return spaceComputeUpdatePlanFor(c.TemplateFiles, c.MirrorDir, spaceID, version, c.readFile, c.Caps)
}

// spaceComputeUpdatePlanFor is the package-level drift computation shared by
// `space update` (spaceComputeUpdatePlan, above) and `doctor`'s "space
// scaffolding current" row (doctorCheckScaffoldingCurrent, cmd_doctor.go) —
// ONE owner for "is this space behind the embedded template", never a
// second implementation. templateFiles is the embedded space-template/
// tree; mirrorDir is the space's local mirror working directory; readFile
// is DI-seamed (nil defaults to os.ReadFile) so a caller — a test, or
// doctor's own read-only check — never needs a real filesystem. It performs
// NO write — pure diff, safe for --dry-run, a real run, and doctor's
// read-only row alike.
//
// caps is the opened host's declared capabilities, never a host kind; both
// callers pass them, and spaceTemplatePathApplies reads them. A template path that
// does not apply is not part of that space at all, so it is skipped silently
// instead of being proposed or reported as "not propagated". The zero value (a
// host that could not be opened) applies the whole template.
func spaceComputeUpdatePlanFor(templateFiles fs.FS, mirrorDir, spaceID, version string, readFile func(string) ([]byte, error), caps host.Capabilities) (spaceUpdatePlan, error) {
	if readFile == nil {
		readFile = os.ReadFile
	}

	var plan spaceUpdatePlan
	err := fs.WalkDir(templateFiles, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !spaceTemplatePathApplies(caps, p) {
			return nil
		}
		templateData, rerr := fs.ReadFile(templateFiles, p)
		if rerr != nil {
			return fmt.Errorf("cannot read embedded %s: %w", p, rerr)
		}
		// The plan may only ever propose paths the FUNNEL can carry. The
		// funnel admits exactly space.IsInfrastructurePath (the shared
		// predicate — see its doc for why this is not a second copy);
		// anything else is refused with ErrWrongSection, which would fail
		// the entire write over a file nobody asked to update. The real
		// template carries such files (README.md), so this is not
		// hypothetical — the e2e tier caught it.
		if !space.IsInfrastructurePath(p) {
			if _, listed := spaceUpdateDispositionTable[p]; listed {
				// A disposition row that the funnel cannot carry is a
				// contradiction in this command's own configuration.
				return fmt.Errorf("disposition table lists %s, which is not a space-infrastructure path the funnel can carry", p)
			}
			// A space on this machine keeps decisions/ and vendored/ from its
			// root commit; the funnel cannot rewrite them, and they are not
			// "outside what this command may write" news to its operator.
			if !caps.OnThisMachine {
				plan.skipped = append(plan.skipped, p)
			}
			return nil
		}

		substituted := spaceApplySubstitutions(p, templateData, spaceID, version)

		mirrorPath := filepath.Join(mirrorDir, filepath.FromSlash(p))
		current, rerr := readFile(mirrorPath)
		exists := true
		if rerr != nil {
			if !os.IsNotExist(rerr) {
				return fmt.Errorf("cannot inspect %s: %w", mirrorPath, rerr)
			}
			exists = false
		}

		disposition, listed := spaceUpdateDispositionTable[p]

		switch disposition {
		case spaceDispositionFieldManaged:
			// space.yaml: the template's own skeleton is irrelevant to the
			// file's BODY — only the mirror's own current bytes are
			// rewritten, and only the min_binary_version field within them
			// (reuses spaceMinVersionPattern, the exact regex `space init`
			// uses). The template IS the authority for that one value —
			// see spaceUpdateFloor for why the running binary's version is
			// deliberately not the source.
			if !exists {
				return fmt.Errorf("%s: expected in every connected space but is missing from the mirror", p)
			}
			templateFloor, ok := spaceMinVersionValue(templateData)
			if !ok {
				return fmt.Errorf("the embedded template's %s declares no min_binary_version — cannot decide the space's write floor", p)
			}
			currentFloor, ok := spaceMinVersionValue(current)
			if !ok {
				// Silently doing nothing here would leave the space
				// permanently un-floored while reporting success.
				return fmt.Errorf("%s in the mirror declares no min_binary_version — fix the space manifest before updating", p)
			}
			plan.currentFloor = currentFloor

			nextFloor, changed, ferr := spaceUpdateFloor(currentFloor, templateFloor)
			if ferr != nil {
				return ferr
			}
			if !changed {
				if currentFloor != templateFloor {
					plan.drift = append(plan.drift, fmt.Sprintf(
						"advisory: %s pins min_binary_version %s, above the template's %s — left as is (the floor never converges downward)",
						p, currentFloor, templateFloor))
				}
				return nil
			}
			updated := spaceMinVersionPattern.ReplaceAll(current, []byte("${1}"+nextFloor))
			if !bytes.Equal(updated, current) {
				plan.writes = append(plan.writes, space.FileWrite{Path: p, Content: updated})
				plan.summary = append(plan.summary, fmt.Sprintf("field-update %s (min_binary_version %s -> %s, the template's floor)", p, currentFloor, nextFloor))
			}
		case spaceDispositionSeeded:
			// A seeded file's identity is the ROLE it plays, not the path the
			// template happens to use. GitHub resolves CODEOWNERS from
			// .github/, the repo root, or docs/ — first match wins — so a
			// space that keeps its real owners in .github/CODEOWNERS already
			// HAS one. Comparing paths instead of roles would drop a root
			// CODEOWNERS full of @REPLACE_WITH_ORG placeholders next to it:
			// inert today (the .github/ copy wins), but noise in the repo,
			// an error in GitHub's CODEOWNERS UI, and a silent
			// gates-nothing takeover the day the real file moves.
			// Found on the live getvisa space, invisible to the fixtures.
			if !exists {
				if alt, found := spaceSeededElsewhereIn(mirrorDir, p, readFile); found {
					plan.drift = append(plan.drift, fmt.Sprintf(
						"advisory: template ships %s, this space keeps it at %s — left untouched (seeded, one per space)", p, alt))
					return nil
				}
			}
			switch {
			case !exists:
				plan.writes = append(plan.writes, space.FileWrite{Path: p, Content: substituted})
				plan.summary = append(plan.summary, fmt.Sprintf("add %s", p))
			case !bytes.Equal(current, substituted):
				plan.drift = append(plan.drift, fmt.Sprintf("advisory: %s exists and differs from the current template — left untouched (seeded, customize-once file)", p))
			}
		default: // spaceDispositionManaged — the fixed rows above, or an
			// unlisted template path treated the same way ONLY while it is
			// absent from the space (AC-951.1); once present, an unlisted
			// path is presumed space-owned and this command never touches
			// it again.
			if !listed && exists {
				return nil
			}
			switch {
			case !exists:
				plan.writes = append(plan.writes, space.FileWrite{Path: p, Content: substituted})
				plan.summary = append(plan.summary, fmt.Sprintf("add %s", p))
			case !bytes.Equal(current, substituted):
				plan.writes = append(plan.writes, space.FileWrite{Path: p, Content: substituted})
				plan.summary = append(plan.summary, fmt.Sprintf("update %s", p))
			}
		}
		return nil
	})
	if err != nil {
		return spaceUpdatePlan{}, err
	}
	return plan, nil
}

// spaceUpdateWired reports a clear "not wired" error when the lead has not
// yet supplied `space update`'s own DI fields — `a2a space init` never
// touches any of them and keeps working with all six left zero (this
// package's "nil means not wired" convention); `a2a space update` needs a
// connected space and refuses cleanly here rather than nil-panicking deeper
// in (e.g. on a nil Funnel).
func (c *SpaceCommand) spaceUpdateWired() error {
	if c.Funnel == nil || c.MirrorDir == "" || c.SpaceID == "" || c.OwnSystem == "" ||
		c.HostCfg == (SubmitHostConfig{}) {
		return fmt.Errorf("not wired for a connected space (Funnel/MirrorDir/SpaceID/OwnSystem/HostCfg) — connect a space first")
	}
	return nil
}

// spaceUpdateDirectiveLines renders the two admin-only migration steps as
// `scope: space` directives (spec 31's directive model, applied here per
// spec 35 §T2/AC-952.1: a2a PRINTS the exact command, a human/agent runs
// it — a2a itself calls no admin API; internal/host's Host interface
// exposes no branch-protection primitive at all, so that is structural,
// not just a convention this command happens to follow). owner/name
// identify the space's GitHub repo; baseBranch is the PR's target branch
// (branch protection is a per-branch GitHub setting).
func spaceUpdateDirectiveLines(owner, name, baseBranch string) []string {
	repo := owner + "/" + name
	return []string{
		// Stated as a CONDITION, not as a fact about this repo. a2a calls no
		// admin API — internal/host exposes no branch-protection primitive at
		// all — so this command cannot know which context protection requires
		// and prints the directive unconditionally. Asserting "this PR cannot
		// merge" is therefore a claim beyond what the code observed, and it is
		// false for every already-migrated space: it told an operator whose
		// protection was already on the compound context to go fix it, and
		// would say so again on every future `space update`, forever. A
		// directive that is wrong for the migrated majority is one people learn
		// to skip — including the time it is right.
		"scope: space directive — prerequisite (spec 35 §T3: IF protection still requires the old flat context, this PR cannot merge until that is changed)",
		"  why: the reusable-workflow caller (spec 33 §11) surfaces the compound context \"a2a-validate / validate\", never the old flat \"a2a-validate\"",
		"  skip if: your required check is already \"a2a-validate / validate\" — a2a calls no admin API, so it cannot check this for you",
		// Byte-identical to docs/runbooks/space-bootstrap.md's "P33
		// migration" step — that runbook is the SSOT an operator already
		// follows, and two different commands for one job is how a
		// half-applied protection change happens.
		fmt.Sprintf(`  run: gh api -X PUT repos/%s/branches/%s/protection/required_status_checks -f 'checks[][context]=a2a-validate / validate'`, repo, baseBranch),
		"scope: space directive — cleanup (optional: P33 removed the need for this secret)",
		fmt.Sprintf("  run: gh secret delete A2A_BINARY_FETCH_TOKEN --repo %s", repo),
	}
}

// spaceUpdatePRBody renders the PR body for a `space update` write: it must
// state that the required-check rename is a prerequisite (spec 35 §T3) —
// the PR cannot merge while protection still requires the old flat context
// — plus the same directive commands, for a reviewer who never runs
// `a2a space update` themselves.
func spaceUpdatePRBody(owner, name, baseBranch string) string {
	var b strings.Builder
	b.WriteString("a2a space update: sync this space's scaffolding with the current embedded template.\n\n")
	b.WriteString("Prerequisite (spec 35 §T3): IF branch protection's required status check is still the flat `a2a-validate`, this PR cannot merge until it is renamed to the compound `a2a-validate / validate` — the reusable-workflow caller shape (spec 33 §11) never reports the old flat context, so the PR would otherwise hang \"Expected — waiting for status to be reported\". Already on the compound context? Nothing to do; a2a calls no admin API and cannot check this for you.\n\n")
	for _, line := range spaceUpdateDirectiveLines(owner, name, baseBranch) {
		b.WriteString(line)
		b.WriteString("\n")
	}
	return b.String()
}

// runUpdate implements `a2a space update [--space <id>] [--dry-run|--check] [--wait]` (spec
// 35): diff the connected space's scaffolding against the embedded
// template, print it, and (without --dry-run) submit it through the
// existing write funnel with AllowSpaceInfrastructure set. Exit codes:
// 2 = usage error; 1 = not wired / version guard / diff error / funnel
// error, or under --check a space that is behind; 0 = success (including
// the idempotent already-current no-op).
//
// --check is --dry-run whose exit code answers "is this space current?".
// A dry run exits 0 with a diff pending, so the release notes' detect
// `a2a space update --dry-run` passed for a space that was behind and fired
// only on an error; --check is what those detects run instead.
func (c *SpaceCommand) runUpdate(ctx context.Context, args []string, stdio IO) int {
	fset := flag.NewFlagSet("space update", flag.ContinueOnError)
	fset.SetOutput(stdio.Stderr)
	spaceFlag := fset.String("space", "", "space id (defaults to the connected space)")
	dryRun := fset.Bool("dry-run", false, "print the scaffolding diff without writing or pushing")
	check := fset.Bool("check", false, "like --dry-run, and exit 1 while the space is behind the embedded template")
	wait := fset.Bool("wait", false, "after opening the PR, poll until it merges and then refresh the local mirror")
	approve := fset.Bool("approve", false, "approve the manifest change (G4) this update makes (confirm spaces)")
	if err := fset.Parse(args); err != nil {
		return 2
	}
	if fset.NArg() > 0 {
		_, _ = fmt.Fprintln(stdio.Stderr, "usage: a2a space update [--space <id>] [--dry-run|--check] [--wait] [--approve]")
		return 2
	}
	if *check {
		*dryRun = true
	}
	if code, refused := gateApproveHasNoEffect(stdio, "space update", *approve, c.Caps.ReviewsWrites); refused {
		return code
	}
	if *wait && *dryRun {
		_, _ = fmt.Fprintln(stdio.Stderr, "space update: --wait and --dry-run are contradictory: a dry run opens no PR to wait for")
		return 2
	}
	if *wait && c.AwaitPR == nil {
		_, _ = fmt.Fprintln(stdio.Stderr, "space update: --wait is not wired in this build; open the PR without it and run `a2a sync` after it merges")
		return 1
	}

	if err := c.spaceUpdateWired(); err != nil {
		_, _ = fmt.Fprintf(stdio.Stderr, "space update: %v\n", err)
		return 1
	}
	if *spaceFlag != "" && *spaceFlag != c.SpaceID {
		_, _ = fmt.Fprintf(stdio.Stderr, "space update: unknown space %q (connected space is %q)\n", *spaceFlag, c.SpaceID)
		return 1
	}

	// Capability pre-flight. A real run REFUSES here rather than computing a
	// plan, printing it in full with both directives, and only then dying on
	// a raw git push rejection — which reads as "it worked, then broke".
	// --dry-run still shows the plan (that is what it is for) but says the
	// run would be refused, so the scope is learned BEFORE it matters.
	// A space that lands from a client carries no workflow files to write, so it
	// needs no workflow scope; a space on this machine has no token to probe either.
	var scopeRefusal, scopeNote string
	if spaceHasServerEnforcement(c.Caps) {
		scopeRefusal, scopeNote = c.spaceCheckWorkflowScope(ctx)
	}
	if scopeNote != "" {
		_, _ = fmt.Fprintf(stdio.Stdout, "space update: %s\n", scopeNote)
	}
	if scopeRefusal != "" && !*dryRun {
		_, _ = fmt.Fprintf(stdio.Stderr, "space update: %s\n", scopeRefusal)
		return 1
	}

	// Version guard (fail closed), same as `space init` — a dev build must
	// not pin a caller ref / min_binary_version to a release that does not
	// exist.
	cleanVersion, err := spaceCleanVersion(c.Version)
	if err != nil {
		_, _ = fmt.Fprintf(stdio.Stderr, "space update: refusing to update — %v\n", err)
		return 1
	}

	plan, err := c.spaceComputeUpdatePlan(c.SpaceID, cleanVersion)
	if err != nil {
		_, _ = fmt.Fprintf(stdio.Stderr, "space update: %v\n", err)
		return 1
	}

	for _, note := range plan.drift {
		_, _ = fmt.Fprintf(stdio.Stdout, "space update: %s\n", note)
	}
	if len(plan.skipped) > 0 {
		_, _ = fmt.Fprintf(stdio.Stdout,
			"space update: not propagated (outside the space-infrastructure paths this command may write): %s\n",
			strings.Join(plan.skipped, ", "))
	}

	if len(plan.writes) == 0 {
		_, _ = fmt.Fprintf(stdio.Stdout, "space update: %s is already current with the embedded template — nothing to do\n", c.SpaceID)
		return 0
	}

	_, _ = fmt.Fprintln(stdio.Stdout, "space update: scaffolding diff against the embedded template:")
	for _, line := range plan.summary {
		_, _ = fmt.Fprintf(stdio.Stdout, "  %s\n", line)
	}

	// c.HostCfg.BaseBranch is resolved by the caller (cmd/a2a/wire.go's
	// resolveLifecycleDepsWithPolicy, via space.ResolveBaseBranch) before
	// constructing this command — an empty value here is a wiring bug, not
	// something to guess past with the "main" literal wave 5b already
	// deleted one layer down, in space's own write funnel
	// (no-silent-yes-2026-08 Group A).
	baseBranch := c.HostCfg.BaseBranch
	if baseBranch == "" {
		_, _ = fmt.Fprintf(stdio.Stderr, "space update: %v\n", errMissingHostBaseBranch)
		return 1
	}
	// The two directives are GitHub branch-protection steps; a space that lands
	// from a client has no protection to change.
	if spaceHasServerEnforcement(c.Caps) {
		for _, line := range spaceUpdateDirectiveLines(c.HostCfg.Repo.Owner, c.HostCfg.Repo.Name, baseBranch) {
			_, _ = fmt.Fprintf(stdio.Stdout, "space update: %s\n", line)
		}
	}

	if *dryRun {
		if scopeRefusal != "" {
			_, _ = fmt.Fprintf(stdio.Stdout, "space update: WOULD BE REFUSED — %s\n", scopeRefusal)
		}
		_, _ = fmt.Fprintln(stdio.Stdout, "space update: --dry-run — no files written, nothing pushed")
		if *check {
			_, _ = fmt.Fprintf(stdio.Stderr, "space update: %s is behind the embedded template — run `a2a space update --space %s`\n", c.SpaceID, c.SpaceID)
			return 1
		}
		return 0
	}

	// G4: an update whose changed set carries space.yaml (the floor bump) is a
	// manifest change. Judged under the mode the mirror's tip declares, before
	// any branch or journal entry exists.
	var approvedGates []string
	if spaceWritesManifest(plan.writes) {
		_, tip, code := c.spaceTipManifest(stdio, "space update")
		if code != 0 {
			return code
		}
		approved, gateCode, refused := gateJudgeWrite(stdio, "space update", tip.EffectiveGates(c.Caps.ReviewsWrites), []string{spaceGateManifest}, *approve)
		if refused {
			return gateCode
		}
		approvedGates = approved
	}

	commitMsg := "a2a(space-update): sync scaffolding with the embedded template"
	prBody := spaceUpdatePRBody(c.HostCfg.Repo.Owner, c.HostCfg.Repo.Name, baseBranch)
	if !spaceHasServerEnforcement(c.Caps) {
		prBody = "a2a space update: sync this space's scaffolding with the current embedded template.\n"
	}
	req := space.SubmitRequest{
		RepoDir:                  c.MirrorDir,
		System:                   c.OwnSystem,
		Verb:                     "space-update",
		ArtifactID:               "scaffolding",
		Files:                    plan.writes,
		CommitMessage:            commitMsg,
		CommitAuthorName:         c.HostCfg.CommitAuthorName,
		CommitAuthorEmail:        c.HostCfg.CommitAuthorEmail,
		RemoteURL:                c.HostCfg.RemoteURL,
		Repo:                     c.HostCfg.Repo,
		BaseBranch:               baseBranch,
		PRTitle:                  commitMsg,
		PRBody:                   prBody,
		Credential:               c.HostCfg.Credential,
		MinBinaryVersion:         plan.currentFloor,
		AllowSpaceInfrastructure: true,
		ApprovedGates:            approvedGates,
	}

	result, err := c.Funnel.Submit(ctx, req)
	if err != nil {
		_, _ = fmt.Fprintf(stdio.Stderr, "space update: %v\n", err)
		return 1
	}

	switch result.State {
	case space.WriteStateAlreadyOpen, space.WriteStateAlreadyMerged:
		_, _ = fmt.Fprintf(stdio.Stdout, "space update: already submitted (PR %s, %s)\n", result.PRURL, result.State)
	default:
		_, _ = fmt.Fprintf(stdio.Stdout, "space update: opened PR %s (%s)\n", result.PRURL, result.State)
		warnAutoMerge(stdio, "space update", result.AutoMergeNote)
	}
	if !*wait {
		spaceUpdateNextStep(stdio)
		return 0
	}
	return c.spaceUpdateWaitForMerge(ctx, stdio, result)
}

// spaceUpdateWaitForMerge is `--wait`: it observes the pull request until the
// host reports it merged, then refreshes the mirror, which is the step whose
// absence made `a2a version` contradict a completed update.
//
// It OBSERVES and never merges. The distinction is the whole reason this is
// opt-in rather than the default: merging is the space's decision, gated by
// its own CI and branch protection and sometimes by a person, and a CLI that
// blocks by default on a human gate is a hung command rather than a complete
// one. Today's own PR could not merge until a required check context was
// changed, and the command said so — it must not have been waiting silently
// while that was true.
func (c *SpaceCommand) spaceUpdateWaitForMerge(ctx context.Context, stdio IO, result space.WriteResult) int {
	if result.Branch == "" {
		_, _ = fmt.Fprintln(stdio.Stderr, "space update: --wait has no branch to observe (the write reported none); run `a2a sync` after the PR merges")
		return 1
	}
	_, _ = fmt.Fprintf(stdio.Stdout, "space update: waiting for %s to merge — this observes, it never merges; Ctrl-C is safe and changes nothing\n", result.PRURL)
	awaited, err := c.AwaitPR(ctx, result.Branch)
	if err != nil {
		// A refusal here is about the PR, not about the update: the branch is
		// pushed and the PR is open either way, so the remedy is always the
		// same two words rather than a re-run of this command.
		_, _ = fmt.Fprintf(stdio.Stderr, "space update: --wait stopped: %v\n", err)
		_, _ = fmt.Fprintln(stdio.Stderr, "space update:   the PR is still open and unchanged; resolve it, then run `a2a sync`")
		return 1
	}
	_, _ = fmt.Fprintf(stdio.Stdout, "space update: merged (%s), and the local mirror is refreshed — `a2a version` now reads the updated space.\n", awaited.PRURL)
	return 0
}

// spaceUpdateNextStep names what actually closes this loop, because the
// command's last line otherwise reads as completion.
//
// It does not: this command OPENS A PULL REQUEST and writes nothing to the
// space. Even after that PR merges, the local mirror is unchanged until
// something fetches it — and `a2a version`, `a2a doctor` and the dashboard all
// read the mirror, never the network. On 2026-08-23 an operator ran this
// command, merged its PR, and was then told by `a2a version` that the space
// was still BEHIND and that the remedy was to run this command again. Nothing
// was broken; one step was missing and nothing named it.
func spaceUpdateNextStep(stdio IO) {
	_, _ = fmt.Fprintln(stdio.Stdout, "space update: next: this opened a PR and changed nothing in the space yet.")
	_, _ = fmt.Fprintln(stdio.Stdout, "space update:   after it merges, run `a2a sync` — the local mirror is what")
	_, _ = fmt.Fprintln(stdio.Stdout, "space update:   `a2a version`, `a2a doctor` and the dashboard read, and it does")
	_, _ = fmt.Fprintln(stdio.Stdout, "space update:   not move on its own. `a2a space update --wait` does both for you.")
}

// --- `a2a space init --local` (local-space-2026-10 spec 03 §T1.1) --------

// spaceLocalSubsetPath reports whether an embedded template path belongs to a
// space that lives on this machine: every path the funnel does NOT treat as
// space infrastructure (decisions/, vendored/), plus space.yaml, minus the
// template's own README.md. It is the ONE definition `space init --local`,
// `space update` (spaceComputeUpdatePlanFor's local mode) and doctor's
// scaffolding row all read, so the three can never disagree about what a
// local space is supposed to contain. Nothing lists files by hand except the
// README.md exclusion: it documents the TEMPLATE, which `space init` already
// tells the operator to delete.
func spaceLocalSubsetPath(p string) bool {
	if p == "README.md" {
		return false
	}
	return p == "space.yaml" || !space.IsInfrastructurePath(p)
}

// spaceServerEnforcementPath reports a template path that exists only for GitHub
// to enforce a write: the Actions workflows, Dependabot (it only bumps the
// workflow pin) and the branch-protection checklist.
func spaceServerEnforcementPath(p string) bool {
	return p == "BRANCH-PROTECTION.md" || p == ".github/dependabot.yml" || strings.HasPrefix(p, ".github/workflows/")
}

// spaceLandsFromClient reports a space on GitHub whose writes this binary judges
// and lands itself (`validation: local`). The zero value of Capabilities declares
// nothing and so is not this: an unwired command keeps the whole template.
func spaceLandsFromClient(caps host.Capabilities) bool {
	return caps.LandsSynchronously && !caps.OnThisMachine
}

// spaceHasServerEnforcement reports a host where a pull request waits on a
// required check: the only kind that needs workflows, a workflow-scoped token and
// branch-protection directives.
func spaceHasServerEnforcement(caps host.Capabilities) bool {
	return !caps.LandsSynchronously && !caps.OnThisMachine
}

// spaceTemplatePathApplies reports whether a template path belongs in a space on
// a host with caps. An existing GitHub space keeps the whole template.
func spaceTemplatePathApplies(caps host.Capabilities, p string) bool {
	switch {
	case caps.OnThisMachine:
		return spaceLocalSubsetPath(p)
	case spaceLandsFromClient(caps):
		return !spaceServerEnforcementPath(p)
	default:
		return true
	}
}

// spaceLocalFiles renders the local subset of the embedded template for
// spaceID: the same substitutions `space init` applies, over the paths
// spaceLocalSubsetPath keeps. Order is the template walk's (lexical).
func (c *SpaceCommand) spaceLocalFiles(spaceID, version string) ([]space.FileWrite, error) {
	if c.TemplateFiles == nil {
		return nil, fmt.Errorf("not wired: no embedded space template")
	}
	var files []space.FileWrite
	err := fs.WalkDir(c.TemplateFiles, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !spaceLocalSubsetPath(p) {
			return nil
		}
		data, rerr := fs.ReadFile(c.TemplateFiles, p)
		if rerr != nil {
			return fmt.Errorf("cannot read embedded %s: %w", p, rerr)
		}
		files = append(files, space.FileWrite{Path: p, Content: spaceApplySubstitutions(p, data, spaceID, version)})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return files, nil
}

// spaceRefuse writes a three-part Refusal (attempted / found / nextStep —
// NewRefusal, P4 answers-that-hold-2026-08 spec 04) to stdio.Stderr and
// returns 1. It renders what its caller composed from the caller's own state
// (the operation, what was met, the command that fixes it); it takes no error
// and formats none. nextStep is a non-empty literal or expression at every
// call site, so NewRefusal's empty-next-step refusal is a structural safety
// net, never an expected path (the shape adaptRefuse / docsRefuse /
// lifecycleRefuse already use).
func spaceRefuse(stdio IO, attempted, found, nextStep string) int {
	refusal, buildFailure := NewRefusal(attempted, found, nextStep)
	if buildFailure != nil {
		_, _ = fmt.Fprintln(stdio.Stderr, "space: internal error building a refusal (empty next step) — this is a bug in cmd_space.go, file one")
		return 1
	}
	_, _ = fmt.Fprintln(stdio.Stderr, refusal)
	return 1
}

// runInitLocal creates (or, on a re-run, finishes) a local space. Exit codes
// follow runInit: 1 = refused / failed, 0 = created or already created.
//
// The order is the point. The bare repository and its ONE root commit come
// first, and the marker plus the pre-receive guard come LAST
// (host.PrepareLocalSpace): the guard refuses a push to main, so arming it
// first would refuse the bootstrap itself. A crash between the two leaves an
// unmarked repository with one root commit declaring this space's id, which
// the re-run branch recognises and completes.
func (c *SpaceCommand) runInitLocal(ctx context.Context, spaceID, dir, gates, flow string, stdio IO) int {
	cleanVersion, err := spaceCleanVersion(c.Version)
	if err != nil {
		return spaceRefuse(stdio,
			"space init --local: refusing to scaffold",
			fmt.Sprintf("this a2a binary is version %q, not a release version (vX.Y.Z), so it cannot pin the space's scaffolding to a release tag", c.Version),
			"install a tagged release of a2a (`a2a version` shows the build you are running; `a2a update` fetches the latest release), then re-run `a2a space init "+spaceID+" --local`")
	}
	if c.Engine == nil {
		_, _ = fmt.Fprintln(stdio.Stderr, "space init --local: not wired (no manifest validator) — this build cannot validate the seeded space.yaml")
		return 1
	}
	files, err := c.spaceLocalFiles(spaceID, cleanVersion)
	if err != nil {
		return spaceRefuse(stdio,
			"space init --local: build the local space scaffold",
			err.Error(),
			"the embedded space template is part of this binary, so this is a build defect rather than your input — run `a2a update` to install a release build and re-run `a2a space init "+spaceID+" --local`; if it persists, report it with `a2a feedback new`")
	}
	// The explicit policy replaces the template's `gates: default` line and
	// adds the `flow:` line. The template file itself is unchanged: a GitHub
	// space keeps `default`, because there the host already reviews.
	files, err = spaceSeedPolicy(files, gates, flow)
	if err != nil {
		return spaceRefuse(stdio,
			"space init --local: write the space's policy into space.yaml",
			err.Error(),
			"the embedded space template is part of this binary, so this is a build defect rather than your input — run `a2a update` to install a release build and re-run `a2a space init "+spaceID+" --local`")
	}
	// Validate before anything touches the disk: the id also becomes a path
	// segment of the default target, so a malformed id must be refused by the
	// manifest schema first, not by the filesystem. The same pass is where a
	// value outside the vocabulary (POL-027) is refused.
	if code := c.spaceValidateSeededManifest(files, stdio); code != 0 {
		return code
	}
	if code := c.spaceCheckPolicyForLocalHost(files, stdio); code != 0 {
		return code
	}

	target := dir
	if target == "" {
		if c.DataRoot == "" {
			_, _ = fmt.Fprintln(stdio.Stderr, "space init --local: not wired (no data root) — pass --dir <path>")
			return 1
		}
		target = filepath.Join(c.DataRoot, "spaces", spaceID+".git")
	}
	abs, err := initCanonicalPath(target)
	if err != nil {
		return spaceRefuse(stdio,
			"space init --local: resolve the target path",
			fmt.Sprintf("cannot resolve %s: %v", target, err),
			"pass --dir with a path whose existing parent directories are readable, then re-run `a2a space init "+spaceID+" --local --dir <path>`")
	}

	nonEmpty, err := spaceDirNonEmpty(abs)
	if err != nil {
		return spaceRefuse(stdio,
			"space init --local: inspect the target directory",
			fmt.Sprintf("cannot inspect %s: %v", abs, err),
			"make "+abs+" a readable directory (or remove it), or pass a different --dir, then re-run `a2a space init "+spaceID+" --local --dir <path>`")
	}
	if nonEmpty {
		return c.spaceInitLocalRerun(ctx, spaceID, abs, stdio)
	}

	_, mkErr := os.Stat(abs)
	existed := mkErr == nil
	if _, err := space.InitLocalSpaceRepo(ctx, abs, files); err != nil {
		if !existed {
			if rmErr := os.RemoveAll(abs); rmErr != nil {
				err = fmt.Errorf("%w (and the partial directory could not be removed: %w)", err, rmErr)
			}
		}
		return spaceRefuse(stdio,
			"space init --local: create the bare repository",
			err.Error(),
			"fix the cause named above (is `git` on PATH, is the target writable?), remove "+abs+" if a partial directory remains, then re-run `a2a space init "+spaceID+" --local --dir "+abs+"`")
	}
	if err := host.PrepareLocalSpace(ctx, abs, space.LocalSpaceBaseBranch); err != nil {
		return spaceRefuse(stdio,
			"space init --local: install the land guard",
			fmt.Sprintf("the repository was created at %s but its land guard could not be installed: %v", abs, err),
			"re-run `a2a space init "+spaceID+" --local --dir "+abs+"` to finish — it is safe to repeat")
	}

	_, _ = fmt.Fprintf(stdio.Stdout, "space init: created local space %s at %s\n", spaceID, abs)
	_, _ = fmt.Fprintln(stdio.Stdout, "space init: next steps, IN THIS ORDER:")
	_, _ = fmt.Fprintf(stdio.Stdout, "  1. from each participant repo: a2a init --system <system> --space %s\n", abs)
	_, _ = fmt.Fprintf(stdio.Stdout, "  2. from the same repo: a2a connect %s\n", abs)
	_, _ = fmt.Fprintln(stdio.Stdout, "  3. from the same repo: a2a space join")
	return 0
}

// Defaults of `space init --local`'s policy flags (spec local-space-2026-10/04
// §T1 and §11): a gated write needs an explicit --approve, and a local space
// scaffolds the short write loop.
const (
	spaceInitDefaultGates = "confirm"
	spaceInitDefaultFlow  = "express"
)

// spaceSeedPolicy sets gates and flow in the rendered space.yaml among files,
// through the same comment-preserving edit `space set` uses.
func spaceSeedPolicy(files []space.FileWrite, gates, flow string) ([]space.FileWrite, error) {
	out := make([]space.FileWrite, len(files))
	copy(out, files)
	for i, f := range out {
		if f.Path != "space.yaml" {
			continue
		}
		content := f.Content
		for _, kv := range [][2]string{{"gates", gates}, {"flow", flow}} {
			edited, err := spaceSetManifestKey(content, kv[0], kv[1])
			if err != nil {
				return nil, err
			}
			content = edited
		}
		out[i].Content = content
	}
	return out, nil
}

// spaceCheckPolicyForLocalHost refuses a seeded manifest the host cannot
// honour before the repository exists: the same CheckGatesForHost every
// manifest writer runs, fed the command's declared capability. `init --local`
// opens no host (the repository does not exist yet), so the wiring leaves Caps
// at its zero value, which declares that nothing reviews writes: a space that
// lives on this machine has no pull request to review in.
func (c *SpaceCommand) spaceCheckPolicyForLocalHost(files []space.FileWrite, stdio IO) int {
	for _, f := range files {
		if f.Path != "space.yaml" {
			continue
		}
		return spaceRefuseViolations(stdio, "space init --local", validate.CheckGatesForHost(f.Content, c.Caps.ReviewsWrites))
	}
	return 0
}

// spaceRefuseViolations prints one three-part refusal per violation and
// returns 1, or returns 0 for an empty list.
func spaceRefuseViolations(stdio IO, attempted string, violations []validate.Violation) int {
	if len(violations) == 0 {
		return 0
	}
	for _, v := range violations {
		spaceRefuse(stdio, attempted, v.Code+": "+v.Message,
			"fix the value named above (gates: default, confirm or autonomous; flow: full or express), then re-run the command")
	}
	return 1
}

// spaceValidateSeededManifest validates the rendered space.yaml of a new local
// space with the injected engine; a manifest that does not validate clean is a
// bug in the template or the id, and is refused before any file is written.
func (c *SpaceCommand) spaceValidateSeededManifest(files []space.FileWrite, stdio IO) int {
	var manifest []byte
	for _, f := range files {
		if f.Path == "space.yaml" {
			manifest = f.Content
		}
	}
	if manifest == nil {
		_, _ = fmt.Fprintln(stdio.Stderr, "space init: the embedded template has no space.yaml")
		return 1
	}
	res, err := c.Engine.ValidateManifest(manifest)
	if err != nil {
		return spaceRefuse(stdio,
			"space init --local: validate the seeded space.yaml",
			fmt.Sprintf("the manifest validator itself failed: %v", err),
			"the validator and schema are embedded in this binary, so this is a build defect — run `a2a update` to install a release build and re-run `a2a space init`; if it persists, report it with `a2a feedback new`")
	}
	if !res.Valid {
		_, _ = fmt.Fprintln(stdio.Stderr, "space init: refusing to create — the seeded space.yaml does not validate:")
		for _, v := range res.Violations {
			_, _ = fmt.Fprintf(stdio.Stderr, "  %s %s: %s\n", v.Code, v.Path, v.Message)
		}
		return 1
	}
	return 0
}

// spaceInitLocalRerun is the re-run branch (go-conventions.md idempotency): the target
// is non-empty, so it is either this space's own local repository, which only
// needs its guard (re)installed, or somebody else's directory, which is
// refused exactly as `space init` refuses any non-empty target.
//
// "Own" is read from the repository, never assumed: a bare repository whose
// main declares spaceID in space.yaml AND that is either marked local (it was
// completed, possibly with an edited hook) or is still the single root commit
// InitLocalSpaceRepo wrote (it crashed before the guard). Nothing is committed.
func (c *SpaceCommand) spaceInitLocalRerun(ctx context.Context, spaceID, abs string, stdio IO) int {
	state, err := space.ReadLocalSpaceRepo(ctx, abs)
	if err != nil {
		return spaceRefuse(stdio,
			"space init --local: inspect the existing target",
			fmt.Sprintf("cannot inspect %s: %v", abs, err),
			"check that "+abs+" is a readable git repository (`git -C "+abs+" log`), or pass a different --dir, then re-run `a2a space init "+spaceID+" --local --dir <path>`")
	}
	marked := false
	if c.Open != nil {
		if h, _, openErr := c.Open(abs); openErr == nil && h != nil {
			marked = h.Capabilities().OnThisMachine
		}
	}
	own := state.IsBareRepo && state.SpaceID == spaceID && (marked || state.RootOnly)
	if !own {
		_, _ = fmt.Fprintf(stdio.Stderr, "space init: %s already exists and is not empty — remove it or pass a different --dir\n", abs)
		return 1
	}
	if err := host.PrepareLocalSpace(ctx, abs, space.LocalSpaceBaseBranch); err != nil {
		return spaceRefuse(stdio,
			"space init --local: re-install the land guard",
			fmt.Sprintf("could not install the land guard at %s: %v", abs, err),
			"make the repository's hooks directory writable, then re-run `a2a space init "+spaceID+" --local --dir "+abs+"` — it is safe to repeat")
	}
	_, _ = fmt.Fprintf(stdio.Stdout, "space init: local space %s already created at %s; guard installed\n", spaceID, abs)
	return 0
}

// --- `a2a space join` (local-space-2026-10 spec 03 §T1.2) ----------------

// spaceSystemIDPattern is the shape a system id must have to be written as
// YAML text and a directory name — the lowercase-slug grammar. It is
// deliberately WIDER than the artifact grammar (hyphens allowed): it also
// judges EXISTING participants, a space id and the old side of a rename. A
// system id that must later MINT artifact ids is judged by
// artifact.IsValidSystem instead (`join`, the new side of `rename-system`,
// `init`) — see fb-20261110-732823.
var spaceSystemIDPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// spaceSystemGrammarRefusal is the one line every verb that registers a NEW
// system id prints when the id cannot mint artifact ids (fb-20261110-732823).
func spaceSystemGrammarRefusal(verb, system string) string {
	return fmt.Sprintf("%s: system id %q is not a valid system id: use %s (^[a-z0-9]+$), because artifact ids cannot be minted from any other",
		verb, system, artifact.SystemGrammar)
}

// spaceJoinSectionDirs are the five section directories a participant owns
// (onboarding.md §9.2; testkit/spacefixture's seed tree), each created with a
// .gitkeep because git tracks files, not directories.
var spaceJoinSectionDirs = []string{"provides", "requires", "exchanges", "events", "docs"}

// spaceJoinStatus is `space join`'s own outcome vocabulary: the two states
// its --json result reports. It is not the event/feedback `status` enum.
type spaceJoinStatus string

const (
	// spaceJoinJoined is the outcome of a join that wrote the participant row.
	spaceJoinJoined spaceJoinStatus = "joined"
	// spaceJoinAlreadyActive is the outcome of a join whose system the
	// manifest already lists as an active participant (nothing was written).
	spaceJoinAlreadyActive spaceJoinStatus = "already-active"
)

// spaceJoinResult is the `--json` shape of a join.
type spaceJoinResult struct {
	Status  spaceJoinStatus `json:"status"`
	System  string          `json:"system"`
	Space   string          `json:"space"`
	Section string          `json:"section"`
}

// runJoin implements `a2a space join [--space <id>] [--json]`. Exit codes:
// 2 = usage error; 1 = not wired / refused / write failure; 0 = joined or
// already an active participant.
func (c *SpaceCommand) runJoin(ctx context.Context, args []string, stdio IO) int {
	fset := flag.NewFlagSet("space join", flag.ContinueOnError)
	fset.SetOutput(stdio.Stderr)
	spaceFlag := fset.String("space", "", "space id (defaults to the connected space)")
	asJSON := fset.Bool("json", false, "print the result as JSON")
	approve := fset.Bool("approve", false, "approve the manifest change (G4) this join makes (confirm spaces)")
	if err := fset.Parse(args); err != nil {
		return 2
	}
	if fset.NArg() > 0 {
		_, _ = fmt.Fprintln(stdio.Stderr, "usage: a2a space join [--space <id>] [--approve] [--json]")
		return 2
	}
	if code, refused := gateApproveHasNoEffect(stdio, "space join", *approve, c.Caps.ReviewsWrites); refused {
		return code
	}
	if err := c.spaceUpdateWired(); err != nil {
		return spaceRefuse(stdio,
			"space join",
			err.Error(),
			"register the local space with `a2a connect <path-to-the-space-repository>` (the path `a2a space init --local` printed), then re-run `a2a space join`")
	}
	if *spaceFlag != "" && *spaceFlag != c.SpaceID {
		_, _ = fmt.Fprintf(stdio.Stderr, "space join: unknown space %q (connected space is %q)\n", *spaceFlag, c.SpaceID)
		return 1
	}
	// A host that does not let a participant assert its own identity (GitHub:
	// an owner is a real login the binary cannot mint) is joined through the
	// space's onboarding manifest PR, never by this verb. Read from the
	// declared capability; the zero value (an unwired command) declares
	// nothing and so refuses.
	if !c.Caps.OwnerIdentitySelfAsserted {
		_, _ = fmt.Fprintf(stdio.Stderr, "space join: %s does not let a system assert its own identity — add %s through the space's onboarding manifest PR (skill onboarding.md, §9.2)\n", c.SpaceID, c.OwnSystem)
		return 1
	}
	system := c.OwnSystem
	// fb-20261110-732823: a hyphenated system id passes the manifest grammar but
	// can never mint an artifact id, so it would join, receive and never author.
	// artifact.IsValidSystem is the grammar artifact ids use; it is strictly
	// narrower than spaceSystemIDPattern, so it also covers every shape that
	// pattern refuses.
	if !artifact.IsValidSystem(system) {
		_, _ = fmt.Fprintln(stdio.Stderr, spaceSystemGrammarRefusal("space join", system))
		return 1
	}
	baseBranch := c.HostCfg.BaseBranch
	if baseBranch == "" {
		_, _ = fmt.Fprintf(stdio.Stderr, "space join: %v\n", errMissingHostBaseBranch)
		return 1
	}
	readFile := c.readFile
	if readFile == nil {
		readFile = os.ReadFile
	}

	rawManifest, err := readFile(filepath.Join(c.MirrorDir, "space.yaml"))
	if err != nil {
		return spaceRefuse(stdio,
			"space join: read the connected space's manifest",
			fmt.Sprintf("cannot read the mirror's space.yaml: %v", err),
			"run `a2a sync` to refresh the mirror (`a2a connect <path-to-the-space-repository>` if the space was never cloned), then re-run `a2a space join`")
	}
	manifest, err := space.ParseManifest(rawManifest)
	if err != nil {
		return spaceRefuse(stdio,
			"space join: parse the connected space's manifest",
			fmt.Sprintf("the mirror's space.yaml is unreadable: %v", err),
			"repair space.yaml in the space repository (the parse error above names the problem), run `a2a sync`, then re-run `a2a space join`")
	}
	spaceJoinWarnNearDuplicates(stdio, manifest, system)
	for _, p := range manifest.Participants {
		if p.System != system {
			continue
		}
		if p.Status != fold.MembershipMember {
			// Re-activating a participant who left is a decision about the
			// space, made in its manifest; a join must not undo it silently.
			_, _ = fmt.Fprintf(stdio.Stderr, "space join: %s is listed in %s with a status other than active — reactivating a participant is a manifest decision, not a join\n", system, c.SpaceID)
			return 1
		}
		return c.spaceJoinReport(stdio, *asJSON, spaceJoinAlreadyActive, system)
	}

	now := c.Now
	if now == nil {
		now = time.Now
	}
	row := fmt.Sprintf("{system: %s, org: local, section: %s, owners: [local:%s], status: active, joined: %s}",
		system, system, system, now().UTC().Format("2006-01-02"))
	updated, err := spaceAddParticipantRow(rawManifest, row)
	if err != nil {
		return spaceRefuse(stdio,
			"space join: add "+system+" to the manifest's participants",
			err.Error(),
			"edit space.yaml in the space repository so `participants:` is a block list (or add the row for "+system+" by hand), run `a2a sync`, then re-run `a2a space join`")
	}
	files := []space.FileWrite{{Path: "space.yaml", Content: updated}}
	for _, f := range spaceJoinSectionFiles(system) {
		// A path the mirror already carries is the section's own content;
		// the join never overwrites it.
		if _, statErr := readFile(filepath.Join(c.MirrorDir, filepath.FromSlash(f.Path))); statErr == nil {
			continue
		}
		files = append(files, f)
	}

	// G4: a join always rewrites space.yaml. The mode is the mirror's tip's,
	// which is the manifest this very command just parsed.
	approvedGates, gateCode, refused := gateJudgeWrite(stdio, "space join", manifest.EffectiveGates(c.Caps.ReviewsWrites), []string{spaceGateManifest}, *approve)
	if refused {
		return gateCode
	}

	commitMsg := "a2a(space-join): add " + system + " as a participant"
	result, err := c.Funnel.Submit(ctx, space.SubmitRequest{
		RepoDir:                  c.MirrorDir,
		System:                   system,
		Verb:                     "space-join",
		ArtifactID:               "participant",
		Files:                    files,
		CommitMessage:            commitMsg,
		CommitAuthorName:         c.HostCfg.CommitAuthorName,
		CommitAuthorEmail:        c.HostCfg.CommitAuthorEmail,
		RemoteURL:                c.HostCfg.RemoteURL,
		Repo:                     c.HostCfg.Repo,
		BaseBranch:               baseBranch,
		PRTitle:                  commitMsg,
		PRBody:                   "a2a space join: add " + system + " to this space's participants, with its section scaffold, in one write.\n",
		Credential:               c.HostCfg.Credential,
		MinBinaryVersion:         manifest.MinBinaryVersion,
		AllowSpaceInfrastructure: true,
		ApprovedGates:            approvedGates,
	})
	if err != nil {
		return spaceRefuse(stdio,
			"space join: submit the participant row for "+system,
			err.Error(),
			"fix the cause named above (`a2a doctor` checks the credential and the connected space), then re-run `a2a space join` — it is safe to repeat: a join already submitted is reported, not duplicated")
	}
	if result.State == space.WriteStateAlreadyOpen || result.State == space.WriteStateAlreadyMerged {
		_, _ = fmt.Fprintf(stdio.Stdout, "space join: already submitted (PR %s, %s)\n", result.PRURL, result.State)
		return 0
	}
	return c.spaceJoinReport(stdio, *asJSON, spaceJoinJoined, system)
}

// --- `a2a space set` (local-space-2026-10 spec 04 §T1) -------------------

// spaceGateManifest is the gate a manifest change sits behind (spec 04 §T1.2,
// G4). It is the gate's id as the trailer records it, not a vocabulary word of
// this file.
const spaceGateManifest = "G4"

// spaceWritesManifest reports whether a write's changed set includes
// space.yaml, the only input G4 reads.
func spaceWritesManifest(files []space.FileWrite) bool {
	for _, f := range files {
		if f.Path == "space.yaml" {
			return true
		}
	}
	return false
}

// spaceTipManifest reads and parses the mirror's space.yaml, the manifest of
// the tip a write is judged against, and returns its raw bytes for the one
// caller that edits them.
func (c *SpaceCommand) spaceTipManifest(stdio IO, verb string) ([]byte, space.Manifest, int) {
	readFile := c.readFile
	if readFile == nil {
		readFile = os.ReadFile
	}
	raw, err := readFile(filepath.Join(c.MirrorDir, "space.yaml"))
	if err != nil {
		return nil, space.Manifest{}, spaceRefuse(stdio,
			verb+": read the connected space's manifest",
			fmt.Sprintf("cannot read the mirror's space.yaml: %v", err),
			"run `a2a sync` to refresh the mirror (`a2a connect <path-to-the-space-repository>` if the space was never cloned), then re-run `a2a "+verb+"`")
	}
	manifest, err := space.ParseManifest(raw)
	if err != nil {
		return nil, space.Manifest{}, spaceRefuse(stdio,
			verb+": parse the connected space's manifest",
			fmt.Sprintf("the mirror's space.yaml is unreadable: %v", err),
			"repair space.yaml in the space repository (the parse error above names the problem), run `a2a sync`, then re-run `a2a "+verb+"`")
	}
	return raw, manifest, 0
}

// runSet implements `a2a space set <gates|flow> <value> [--space <id>]
// [--approve]`. Exit codes: 2 = usage; 1 = refused / not wired / write
// failure; 0 = set, or already that value.
//
// The order is the contract. An unchanged value is answered before anything
// else is judged (nothing is written, so nothing needs approving); then the
// vocabulary (POL-027, from the engine that owns it), then whether the host
// can honour the value (POL-028), and only then the approval, judged under
// the TIP's mode, never the candidate's: a write that flips confirm to
// autonomous is a G4 write in a confirm space and needs --approve itself.
func (c *SpaceCommand) runSet(ctx context.Context, args []string, stdio IO) int {
	fset := flag.NewFlagSet("space set", flag.ContinueOnError)
	fset.SetOutput(stdio.Stderr)
	spaceFlag := fset.String("space", "", "space id (defaults to the connected space)")
	approve := fset.Bool("approve", false, "approve the manifest change (G4) this write makes (confirm spaces)")
	positionals, err := parseArgsAnyOrder(fset, args)
	if err != nil {
		return 2
	}
	if len(positionals) != 2 || (positionals[0] != "gates" && positionals[0] != "flow") {
		_, _ = fmt.Fprintln(stdio.Stderr, "usage: a2a space set <gates|flow> <value> [--space <id>] [--approve]")
		return 2
	}
	key, value := positionals[0], positionals[1]
	if code, refused := gateApproveHasNoEffect(stdio, "space set", *approve, c.Caps.ReviewsWrites); refused {
		return code
	}
	if wiredErr := c.spaceUpdateWired(); wiredErr != nil {
		return spaceRefuse(stdio,
			"space set",
			wiredErr.Error(),
			"register the space with `a2a connect <url-or-path-of-the-space-repository>`, then re-run `a2a space set "+key+" "+value+"`")
	}
	if *spaceFlag != "" && *spaceFlag != c.SpaceID {
		_, _ = fmt.Fprintf(stdio.Stderr, "space set: unknown space %q (connected space is %q)\n", *spaceFlag, c.SpaceID)
		return 1
	}
	baseBranch := c.HostCfg.BaseBranch
	if baseBranch == "" {
		_, _ = fmt.Fprintf(stdio.Stderr, "space set: %v\n", errMissingHostBaseBranch)
		return 1
	}
	raw, tip, code := c.spaceTipManifest(stdio, "space set")
	if code != 0 {
		return code
	}

	current := spacePolicyValue(tip, key)
	if current.valid && current.text == value {
		_, _ = fmt.Fprintf(stdio.Stdout, "space set: %s already %s\n", key, value)
		return 0
	}

	candidate, editErr := spaceSetManifestKey(raw, key, value)
	if editErr != nil {
		return spaceRefuse(stdio,
			"space set "+key+" "+value,
			editErr.Error(),
			"edit space.yaml in the space repository by hand (`"+key+": "+value+"` as a top-level line), run `a2a sync`, then re-run `a2a space set "+key+" "+value+"`")
	}
	if c.Engine == nil {
		_, _ = fmt.Fprintln(stdio.Stderr, "space set: not wired (no manifest validator) — this build cannot validate the edited space.yaml")
		return 1
	}
	res, validateErr := c.Engine.ValidateManifest(candidate)
	if validateErr != nil {
		return spaceRefuse(stdio,
			"space set: validate the edited space.yaml",
			fmt.Sprintf("the manifest validator itself failed: %v", validateErr),
			"the validator and schema are embedded in this binary, so this is a build defect — run `a2a update` to install a release build and re-run `a2a space set "+key+" "+value+"`; if it persists, report it with `a2a feedback new`")
	}
	if !res.Valid {
		violations := make([]validate.Violation, 0, len(res.Violations))
		violations = append(violations, res.Violations...)
		return spaceRefuseViolations(stdio, "space set "+key+" "+value, violations)
	}
	if code := spaceRefuseViolations(stdio, "space set "+key+" "+value, validate.CheckGatesForHost(candidate, c.Caps.ReviewsWrites)); code != 0 {
		return code
	}
	approvedGates, gateCode, refused := gateJudgeWrite(stdio, "space set", tip.EffectiveGates(c.Caps.ReviewsWrites), []string{spaceGateManifest}, *approve)
	if refused {
		return gateCode
	}

	commitMsg := "a2a(space-set): set " + key + " to " + value
	result, submitErr := c.Funnel.Submit(ctx, space.SubmitRequest{
		RepoDir:                  c.MirrorDir,
		System:                   c.OwnSystem,
		Verb:                     "space-set",
		ArtifactID:               key,
		Files:                    []space.FileWrite{{Path: "space.yaml", Content: candidate}},
		CommitMessage:            commitMsg,
		CommitAuthorName:         c.HostCfg.CommitAuthorName,
		CommitAuthorEmail:        c.HostCfg.CommitAuthorEmail,
		RemoteURL:                c.HostCfg.RemoteURL,
		Repo:                     c.HostCfg.Repo,
		BaseBranch:               baseBranch,
		PRTitle:                  commitMsg,
		PRBody:                   "a2a space set: set `" + key + "` to `" + value + "` in this space's manifest.\n",
		Credential:               c.HostCfg.Credential,
		MinBinaryVersion:         tip.MinBinaryVersion,
		AllowSpaceInfrastructure: true,
		ApprovedGates:            approvedGates,
	})
	if submitErr != nil {
		return spaceRefuse(stdio,
			"space set: submit the "+key+" change",
			submitErr.Error(),
			"fix the cause named above (`a2a doctor` checks the credential and the connected space), then re-run `a2a space set "+key+" "+value+"` — it is safe to repeat")
	}
	if result.State == space.WriteStateAlreadyOpen || result.State == space.WriteStateAlreadyMerged {
		_, _ = fmt.Fprintf(stdio.Stdout, "space set: already submitted (PR %s, %s)\n", result.PRURL, result.State)
		return 0
	}
	_, _ = fmt.Fprintf(stdio.Stdout, "space set: %s %s -> %s\n", key, current.text, value)
	return 0
}

// spacePolicy is one policy key's value as the manifest declares it: its text
// and whether that text is inside the vocabulary.
type spacePolicy struct {
	text  string
	valid bool
}

// spacePolicyValue reads `gates` or `flow` from a parsed manifest through the
// vocabulary's own parser (contract.ParseGatesSetting / ParseFlowSetting), so
// an absent key reads as its default and a value outside the vocabulary is
// reported as invalid with the text it carried.
func spacePolicyValue(m space.Manifest, key string) spacePolicy {
	if key == "gates" {
		if setting, ok := contract.ParseGatesSetting(m.Gates); ok {
			return spacePolicy{text: string(setting), valid: true}
		}
		return spacePolicy{text: fmt.Sprint(m.Gates)}
	}
	if setting, ok := contract.ParseFlowSetting(m.Flow); ok {
		return spacePolicy{text: string(setting), valid: true}
	}
	return spacePolicy{text: fmt.Sprint(m.Flow)}
}

// spaceSetManifestKey sets one top-level scalar key in space.yaml by text
// surgery, never a marshal round trip: the manifest is the space's own file and
// re-encoding it would drop the template's comments and key order (the
// discipline spaceAddParticipantRow follows). An existing line keeps its
// trailing comment, at its column when the new value fits; an absent key is
// appended as a last line. A key whose value is not a plain scalar is refused
// rather than guessed at, and the edit must read back as the new value.
func spaceSetManifestKey(raw []byte, key, value string) ([]byte, error) {
	lines := strings.Split(string(raw), "\n")
	prefix := key + ":"
	at := -1
	for i, l := range lines {
		if strings.HasPrefix(l, prefix) {
			at = i
			break
		}
	}
	if at >= 0 {
		rest := strings.TrimPrefix(lines[at], prefix)
		body, comment := rest, ""
		if i := strings.Index(rest, "#"); i >= 0 {
			body, comment = rest[:i], rest[i:]
		}
		old := strings.TrimSpace(body)
		if old == "" || strings.ContainsAny(old[:1], "[{&*|>!") {
			return nil, fmt.Errorf("space.yaml's `%s:` is %q, a form `space set` cannot edit in place", key, old)
		}
		line := prefix + " " + value
		if comment != "" {
			pad := len(prefix) + len(body) - len(line)
			if pad < 1 {
				pad = 1
			}
			line += strings.Repeat(" ", pad) + comment
		}
		lines[at] = line
	} else {
		if n := len(lines); n > 0 && lines[n-1] == "" {
			lines = lines[:n-1]
		}
		lines = append(lines, prefix+" "+value, "")
	}
	updated := []byte(strings.Join(lines, "\n"))
	after, err := space.ParseManifest(updated)
	if err != nil {
		return nil, fmt.Errorf("the edited space.yaml does not parse: %w", err)
	}
	before, err := space.ParseManifest(raw)
	if err != nil {
		return nil, fmt.Errorf("space.yaml is unreadable: %w", err)
	}
	if got := fmt.Sprint(spaceRawPolicy(after, key)); got != value || len(after.Participants) != len(before.Participants) {
		return nil, fmt.Errorf("could not set `%s:` in space.yaml in place", key)
	}
	return updated, nil
}

// spaceRawPolicy is a manifest's undecoded policy value for key.
func spaceRawPolicy(m space.Manifest, key string) any {
	if key == "space" {
		// `space rename` sets the id through spaceSetManifestKey; the edit must
		// read back as the new id.
		return m.Space
	}
	if key == "gates" {
		return m.Gates
	}
	return m.Flow
}

// --- `a2a space leave` (fb-20261113-389684) --------------------------------

// runLeave implements `a2a space leave <system> [--space <id>] [--approve]`:
// offboarding as onboarding.md prescribes it — the participant's manifest
// status becomes `left`, and its section stays for history. Exit codes: 2 =
// usage; 1 = refused / not wired / write failure; 0 = marked left, or already
// left.
//
// It is the only way a local space can perform that act: its pre-receive hook
// refuses a raw push, so a hand edit of space.yaml cannot land. It does not
// revoke credentials or edit CODEOWNERS (the other two offboarding steps on a
// GitHub space); its output says so. The order follows runSet: an unchanged
// status is answered before anything is judged, then the edit is validated by
// the manifest engine, and only then is G4 judged under the tip's mode.
func (c *SpaceCommand) runLeave(ctx context.Context, args []string, stdio IO) int {
	const usage = "usage: a2a space leave <system> [--space <id>] [--approve]"
	fset := flag.NewFlagSet("space leave", flag.ContinueOnError)
	fset.SetOutput(stdio.Stderr)
	spaceFlag := fset.String("space", "", "space id (defaults to the connected space)")
	approve := fset.Bool("approve", false, "approve the manifest change (G4) this write makes (confirm spaces)")
	positionals, err := parseArgsAnyOrder(fset, args)
	if err != nil {
		return 2
	}
	if len(positionals) != 1 {
		_, _ = fmt.Fprintln(stdio.Stderr, usage)
		return 2
	}
	system := positionals[0]
	if code, refused := gateApproveHasNoEffect(stdio, "space leave", *approve, c.Caps.ReviewsWrites); refused {
		return code
	}
	if wiredErr := c.spaceUpdateWired(); wiredErr != nil {
		return spaceRefuse(stdio,
			"space leave",
			wiredErr.Error(),
			"register the space with `a2a connect <url-or-path-of-the-space-repository>`, then re-run `a2a space leave "+system+"`")
	}
	if *spaceFlag != "" && *spaceFlag != c.SpaceID {
		_, _ = fmt.Fprintf(stdio.Stderr, "space leave: unknown space %q (connected space is %q)\n", *spaceFlag, c.SpaceID)
		return 1
	}
	baseBranch := c.HostCfg.BaseBranch
	if baseBranch == "" {
		_, _ = fmt.Fprintf(stdio.Stderr, "space leave: %v\n", errMissingHostBaseBranch)
		return 1
	}
	raw, tip, code := c.spaceTipManifest(stdio, "space leave")
	if code != 0 {
		return code
	}

	listed := false
	for _, p := range tip.Participants {
		if p.System != system {
			continue
		}
		listed = true
		if p.Status == fold.MembershipLeft {
			_, _ = fmt.Fprintf(stdio.Stdout, "space leave: %s already left %s\n", system, c.SpaceID)
			return 0
		}
	}
	if !listed {
		return spaceRefuse(stdio,
			"space leave "+system,
			fmt.Sprintf("%s is not a participant of %s: space.yaml lists %s", system, c.SpaceID, spaceParticipantIDs(tip)),
			"name one of the listed systems exactly as space.yaml spells it, then re-run `a2a space leave <system>`")
	}

	candidate, editErr := spaceMarkParticipantLeft(raw, system)
	if editErr != nil {
		return spaceRefuse(stdio,
			"space leave "+system,
			editErr.Error(),
			"report the participant entry's shape with `a2a feedback new` — this verb edits a one-line `- {system: ..., status: active, ...}` row and a block entry with a `status: active` line, and nothing else")
	}
	if c.Engine == nil {
		_, _ = fmt.Fprintln(stdio.Stderr, "space leave: not wired (no manifest validator) — this build cannot validate the edited space.yaml")
		return 1
	}
	res, validateErr := c.Engine.ValidateManifest(candidate)
	if validateErr != nil {
		return spaceRefuse(stdio,
			"space leave: validate the edited space.yaml",
			fmt.Sprintf("the manifest validator itself failed: %v", validateErr),
			"the validator and schema are embedded in this binary, so this is a build defect — run `a2a update` to install a release build and re-run `a2a space leave "+system+"`; if it persists, report it with `a2a feedback new`")
	}
	if !res.Valid {
		violations := make([]validate.Violation, 0, len(res.Violations))
		violations = append(violations, res.Violations...)
		return spaceRefuseViolations(stdio, "space leave "+system, violations)
	}
	approvedGates, gateCode, refused := gateJudgeWrite(stdio, "space leave", tip.EffectiveGates(c.Caps.ReviewsWrites), []string{spaceGateManifest}, *approve)
	if refused {
		return gateCode
	}

	commitMsg := "a2a(space-leave): mark " + system + " as left"
	result, submitErr := c.Funnel.Submit(ctx, space.SubmitRequest{
		RepoDir:                  c.MirrorDir,
		System:                   c.OwnSystem,
		Verb:                     "space-leave",
		ArtifactID:               system,
		Files:                    []space.FileWrite{{Path: "space.yaml", Content: candidate}},
		CommitMessage:            commitMsg,
		CommitAuthorName:         c.HostCfg.CommitAuthorName,
		CommitAuthorEmail:        c.HostCfg.CommitAuthorEmail,
		RemoteURL:                c.HostCfg.RemoteURL,
		Repo:                     c.HostCfg.Repo,
		BaseBranch:               baseBranch,
		PRTitle:                  commitMsg,
		PRBody:                   "a2a space leave: set participant `" + system + "` to `status: left` in this space's manifest. Its section stays, read-only, for history.\n",
		Credential:               c.HostCfg.Credential,
		MinBinaryVersion:         tip.MinBinaryVersion,
		AllowSpaceInfrastructure: true,
		ApprovedGates:            approvedGates,
	})
	if submitErr != nil {
		return spaceRefuse(stdio,
			"space leave: submit the status change for "+system,
			submitErr.Error(),
			"fix the cause named above (`a2a doctor` checks the credential and the connected space), then re-run `a2a space leave "+system+"` — it is safe to repeat")
	}
	if result.State == space.WriteStateAlreadyOpen || result.State == space.WriteStateAlreadyMerged {
		_, _ = fmt.Fprintf(stdio.Stdout, "space leave: already submitted (PR %s, %s)\n", result.PRURL, result.State)
		return 0
	}
	_, _ = fmt.Fprintf(stdio.Stdout, "space leave: %s left %s (status active -> left; its section %s/ stays, read-only)\n", system, c.SpaceID, system)
	_, _ = fmt.Fprintf(stdio.Stdout, "space leave: `a2a submit` now refuses a new request addressed to %s (REF-006); requests already sent to it are not moved\n", system)
	if c.Caps.ReviewsWrites {
		_, _ = fmt.Fprintf(stdio.Stdout, "space leave: also revoke %s's credentials and remove its CODEOWNERS entry (skill onboarding.md, offboarding)\n", system)
	}
	return 0
}

// spaceParticipantIDs is the manifest's participant ids, comma-separated, for
// a refusal that has to say which ids exist.
func spaceParticipantIDs(m space.Manifest) string {
	if len(m.Participants) == 0 {
		return "no participants"
	}
	ids := make([]string, 0, len(m.Participants))
	for _, p := range m.Participants {
		ids = append(ids, p.System)
	}
	return strings.Join(ids, ", ")
}

// spaceStatusActive is the `status: active` field inside one participant entry.
var spaceStatusActive = regexp.MustCompile(`\bstatus:(\s*)active\b`)

// spaceMarkParticipantLeft rewrites one participant's `status: active` to
// `status: left` by text surgery, never a marshal round trip (the discipline
// spaceSetManifestKey and spaceAddParticipantRow follow: the manifest is the
// space's own file). It edits exactly one line inside the entry whose
// `system:` is system — a flow row or a block entry — and the result must
// read back with that participant left and every other participant, and
// every other field of this one, unchanged. Anything else is refused rather
// than guessed at.
func spaceMarkParticipantLeft(raw []byte, system string) ([]byte, error) {
	before, err := space.ParseManifest(raw)
	if err != nil {
		return nil, fmt.Errorf("space.yaml is unreadable: %w", err)
	}
	lines := strings.Split(string(raw), "\n")
	hdr := -1
	for i, l := range lines {
		if strings.HasPrefix(l, "participants:") {
			hdr = i
			break
		}
	}
	if hdr < 0 {
		return nil, fmt.Errorf("space.yaml has no top-level `participants:` key")
	}
	// Each entry of the block list is the span from its `- ` line to the
	// line before the next one; the list ends at the next top-level key.
	type span struct{ from, to int }
	var entries []span
	for i := hdr + 1; i < len(lines); i++ {
		l := lines[i]
		trimmed := strings.TrimSpace(l)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(trimmed, "- ") || trimmed == "-" {
			entries = append(entries, span{i, i + 1})
			continue
		}
		if l[0] != ' ' && l[0] != '\t' {
			break
		}
		if len(entries) > 0 {
			entries[len(entries)-1].to = i + 1
		}
	}
	systemField := regexp.MustCompile(`(^|[\s{,-])system:\s*['"]?` + regexp.QuoteMeta(system) + `['"]?\s*($|[,}#])`)
	at := -1
	for _, e := range entries {
		for i := e.from; i < e.to; i++ {
			if !systemField.MatchString(lines[i]) {
				continue
			}
			if at >= 0 {
				return nil, fmt.Errorf("space.yaml lists %s more than once", system)
			}
			for j := e.from; j < e.to; j++ {
				if spaceStatusActive.MatchString(lines[j]) {
					at = j
					break
				}
			}
			if at < 0 {
				return nil, fmt.Errorf("the participant entry for %s has no `status: active` this verb can edit in place", system)
			}
			break
		}
	}
	if at < 0 {
		return nil, fmt.Errorf("no participant entry for %s was found in a form this verb can edit in place", system)
	}
	loc := spaceStatusActive.FindStringSubmatchIndex(lines[at])
	lines[at] = lines[at][:loc[0]] + "status:" + lines[at][loc[2]:loc[3]] + "left" + lines[at][loc[1]:]
	updated := []byte(strings.Join(lines, "\n"))

	after, err := space.ParseManifest(updated)
	if err != nil {
		return nil, fmt.Errorf("the edited space.yaml does not parse: %w", err)
	}
	if len(after.Participants) != len(before.Participants) {
		return nil, fmt.Errorf("could not mark %s as left in space.yaml in place", system)
	}
	for i, p := range after.Participants {
		want := before.Participants[i]
		if want.System == system {
			want.Status = fold.MembershipLeft
		}
		if !reflect.DeepEqual(p, want) {
			return nil, fmt.Errorf("could not mark %s as left in space.yaml in place", system)
		}
	}
	return updated, nil
}

// spaceNormalizedSystemID folds the spellings two registrations of one
// repository have been seen to differ by — case and separators — so join can
// name a near-duplicate before the space starts routing mail to both.
func spaceNormalizedSystemID(id string) string {
	return strings.NewReplacer("-", "", "_", "", ".", "").Replace(strings.ToLower(id))
}

// spaceJoinWarnNearDuplicates prints, on stderr, every active participant
// whose id differs from system only in case or separators: the shape of one
// repository registered twice (fb-20261113-389684), where mail sent to the
// stale id is read by nobody. It is a warning, not a refusal — two distinct
// systems may legitimately spell alike, and only the operator knows.
func spaceJoinWarnNearDuplicates(stdio IO, m space.Manifest, system string) {
	norm := spaceNormalizedSystemID(system)
	for _, p := range m.Participants {
		if p.System == system || p.Status != fold.MembershipMember || spaceNormalizedSystemID(p.System) != norm {
			continue
		}
		_, _ = fmt.Fprintf(stdio.Stderr,
			"space join: warning: %s is already an active participant and differs from %s only in case or separators — if it is this same repository under an older id, mail sent to %s reaches nobody; retire it with `a2a space leave %s --approve`\n",
			p.System, system, p.System, p.System)
	}
}

// spaceJoinReport prints the outcome in the requested shape and returns 0.
func (c *SpaceCommand) spaceJoinReport(stdio IO, asJSON bool, status spaceJoinStatus, system string) int {
	if asJSON {
		out := spaceJoinResult{Status: status, System: system, Space: c.SpaceID, Section: system + "/"}
		if err := json.NewEncoder(stdio.Stdout).Encode(out); err != nil {
			return spaceRefuse(stdio,
				"space join: print the --json result",
				fmt.Sprintf("the join succeeded but its result could not be written to stdout: %v", err),
				"nothing needs redoing — re-run `a2a space join` (without --json if stdout cannot take it) to read the outcome: it reports already-active, or the open PR, without writing again")
		}
		return 0
	}
	if status == spaceJoinAlreadyActive {
		_, _ = fmt.Fprintf(stdio.Stdout, "space join: %s is already an active participant of %s\n", system, c.SpaceID)
		return 0
	}
	_, _ = fmt.Fprintf(stdio.Stdout, "space join: %s joined %s (section %s/)\n", system, c.SpaceID, system)
	return 0
}

// spaceJoinSectionFiles is the section scaffold a join writes beside the
// manifest row: five .gitkeep directories and an empty consumes registry, the
// shape testkit/spacefixture seeds and onboarding.md §9.2 describes.
func spaceJoinSectionFiles(system string) []space.FileWrite {
	files := make([]space.FileWrite, 0, len(spaceJoinSectionDirs)+1)
	for _, dir := range spaceJoinSectionDirs {
		files = append(files, space.FileWrite{Path: system + "/" + dir + "/.gitkeep", Content: []byte{}})
	}
	files = append(files, space.FileWrite{
		Path:    system + "/consumes.yaml",
		Content: []byte("schema: consumes/v1\nsystem: " + system + "\ndependencies: []\n"),
	})
	return files
}

// spaceAddParticipantRow appends one flow-style participant row (without its
// leading "- ") to space.yaml's `participants:` list by text surgery, never a
// marshal round trip: the manifest is the space's own file, and re-encoding it
// would drop the template's comments and key order (the discipline
// insertCredentialEntry follows for the machine config).
//
// Two shapes are edited in place: the template's `participants: []` (converted
// to block form; its trailing comment and any comment lines that continue it
// stay where they are, and the row lands after them) and an existing block
// list (the row lands after its last item, in the list's own indentation).
// Anything else — a non-empty flow list, an anchor — is refused with a message
// rather than guessed at.
func spaceAddParticipantRow(raw []byte, row string) ([]byte, error) {
	lines := strings.Split(string(raw), "\n")
	hdr := -1
	for i, l := range lines {
		if strings.HasPrefix(l, "participants:") {
			hdr = i
			break
		}
	}
	if hdr < 0 {
		return nil, fmt.Errorf("space.yaml has no top-level `participants:` key — fix the manifest before joining")
	}
	rest := strings.TrimPrefix(lines[hdr], "participants:")
	value := rest
	if i := strings.Index(rest, "#"); i >= 0 {
		value = rest[:i]
	}
	value = strings.TrimSpace(value)

	switch value {
	case "[]":
		// Drop the brackets and keep the comment exactly where it was.
		lines[hdr] = strings.TrimRight("participants:"+strings.Replace(rest, "[]", "", 1), " ")
	case "":
		// Already block form (or a bare key).
	default:
		return nil, fmt.Errorf("space.yaml's `participants:` is %q, a form `join` cannot edit in place — add the row by hand", value)
	}

	// Walk the block that follows the header: item lines are indented or start
	// with "- "; comment-only and blank lines pass through. The row goes after
	// the last item, or, when there is none, after the comment run that
	// continues the header.
	indent := "  "
	last := -1
	commentRunEnd := hdr
	inRun := true
	firstItem := true
	for j := hdr + 1; j < len(lines); j++ {
		l := lines[j]
		t := strings.TrimSpace(l)
		switch {
		case t == "":
			inRun = false
		case strings.HasPrefix(t, "#"):
			if inRun {
				commentRunEnd = j
			}
		case strings.HasPrefix(l, " ") || strings.HasPrefix(l, "\t") || strings.HasPrefix(l, "- ") || l == "-":
			inRun = false
			last = j
			if firstItem && strings.HasPrefix(t, "-") {
				indent = l[:len(l)-len(strings.TrimLeft(l, " \t"))]
				firstItem = false
			}
		default:
			j = len(lines) // the next top-level key ends the block
		}
	}
	at := commentRunEnd
	if last >= 0 {
		at = last
	}
	out := make([]string, 0, len(lines)+1)
	out = append(out, lines[:at+1]...)
	out = append(out, indent+"- "+row)
	out = append(out, lines[at+1:]...)
	updated := []byte(strings.Join(out, "\n"))

	// The edit must read back as exactly the manifest plus one participant.
	before, err := space.ParseManifest(raw)
	if err != nil {
		return nil, fmt.Errorf("space.yaml is unreadable: %w", err)
	}
	after, err := space.ParseManifest(updated)
	if err != nil || len(after.Participants) != len(before.Participants)+1 {
		return nil, fmt.Errorf("could not add the participant row to space.yaml in place — add it by hand")
	}
	return updated, nil
}
