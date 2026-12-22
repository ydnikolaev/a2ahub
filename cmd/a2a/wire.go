package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ydnikolaev/a2ahub/internal/artifact"
	"github.com/ydnikolaev/a2ahub/internal/avatar"
	"github.com/ydnikolaev/a2ahub/internal/cache"
	"github.com/ydnikolaev/a2ahub/internal/cli"
	"github.com/ydnikolaev/a2ahub/internal/datapackage"
	"github.com/ydnikolaev/a2ahub/internal/feedback"
	"github.com/ydnikolaev/a2ahub/internal/fold"
	"github.com/ydnikolaev/a2ahub/internal/host"
	"github.com/ydnikolaev/a2ahub/internal/mcp"
	"github.com/ydnikolaev/a2ahub/internal/notification"
	"github.com/ydnikolaev/a2ahub/internal/schema"
	"github.com/ydnikolaev/a2ahub/internal/space"
	"github.com/ydnikolaev/a2ahub/internal/template"
	"github.com/ydnikolaev/a2ahub/internal/validate"
	iversion "github.com/ydnikolaev/a2ahub/internal/version"
	"github.com/ydnikolaev/a2ahub/skill"
	spacetemplate "github.com/ydnikolaev/a2ahub/space-template"
)

// wire.go is cmd/a2a's single dependency-injection point (ADR-001: "wiring
// only"). Each OP-2xx verb is registered as a dispatch closure that, at
// invocation time, loads the config it needs, resolves the target space,
// constructs the internal/cli command with real core services, and runs it.
// Config-independent verbs (version, template, init) build cheaply; the
// config-dependent verbs (new/validate/submit/sync/doctor) resolve lazily so
// a bare `a2a version` never requires a config file on disk.
//
// The submit closure enforces the AC-201.3 ordering the unit layer cannot
// see: the foreign-section refusal is a config-only check that MUST run
// before any mirror clone/fetch, so a foreign-section artifact never causes
// a network call. SubmitCommand.Run repeats the refusal as defense-in-depth
// for the direct-construction (test) path.

const githubAPIBaseURL = "https://api.github.com"

// githubAPIEnv overrides the REST/GraphQL root. Two callers, one knob:
// GitHub Enterprise (whose API lives on the customer's own host — the same
// concern Actions exposes as GITHUB_API_URL), and the e2e harness, which
// needs the EXEC'd binary to reach a host it controls. Without it every
// host-facing verb — submit, every lifecycle verb, every contract sub-verb,
// feedback submit — is unreachable from a script, so the wiring closures
// that assemble them were never executed by any test (P30).
const githubAPIEnv = "A2A_GITHUB_API"

// githubAPIBase resolves the API root for this process.
func githubAPIBase() string {
	if v := os.Getenv(githubAPIEnv); v != "" {
		return v
	}
	return githubAPIBaseURL
}

// paths bundles the resolved config/staging locations a verb closure needs.
type paths struct {
	projectConfig string // .a2a/config.yaml
	machineConfig string // ~/.config/a2a/config.yaml
	projectRoot   string // cwd (the project the .a2a/ lives in)
	staging       string // .a2a/staging/
}

func resolvePaths() (paths, error) {
	root, err := os.Getwd()
	if err != nil {
		return paths{}, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return paths{}, err
	}
	return paths{
		projectConfig: filepath.Join(root, ".a2a", "config.yaml"),
		machineConfig: filepath.Join(home, ".config", "a2a", "config.yaml"),
		projectRoot:   root,
		staging:       filepath.Join(root, ".a2a", "staging"),
	}, nil
}

// cacheDirOf is the `.a2a/cache/` path — the home the read-surface Store
// reads and the write verbs' pending-merge markers write.
func cacheDirOf(p paths) string {
	return filepath.Join(p.projectRoot, ".a2a", "cache")
}

// a2aDataRootIn is the machine data root under home: where this machine keeps
// what belongs to no project (notification components, local spaces). It is
// spelled here and nowhere else; every consumer takes it from a2aDataRoot (or
// from this, when it already holds the home directory it was handed).
func a2aDataRootIn(home string) string {
	return filepath.Join(home, ".local", "share", "a2a")
}

// a2aDataRoot is the machine data root, `$HOME/.local/share/a2a`. It is the
// ONE definition: `a2a space init --local` injects it into the space command
// (internal/cli never reads the home directory itself), and
// notificationComponentRoot builds on the same value.
func a2aDataRoot() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return a2aDataRootIn(home), nil
}

// stdio builds the injected stream set from the dispatch writers.
func stdio(stdout, stderr io.Writer) cli.IO {
	return cli.IO{Stdin: os.Stdin, Stdout: stdout, Stderr: stderr}
}

// buildCommands returns the dispatch map. Each entry is a closure matching
// the existing `command` signature; it constructs the real verb and runs it.
func buildCommands() map[string]command {
	m := map[string]command{}

	// `a2a version` answers the THREE version axes — binary, release, and each
	// connected space's floor and template pin. It builds the store when there
	// is a project to build it from, and answers the binary axis alone when
	// there is not: a bare `a2a version` outside a project must never require a
	// config file, which is why this entry has always been dependency-free.
	//
	// A store that fails to build is NOT an error here. It is the "no project"
	// case, and the command says which axes it therefore cannot report rather
	// than printing an empty space list that reads like "none connected".
	m["version"] = func(args []string, stdout, stderr io.Writer) int {
		cmd := &cli.VersionCommand{
			Stamp:         versionStamp(),
			BinaryVersion: version,
			Build:         versionBuild(),
			Now:           time.Now,
		}
		if p, err := resolvePaths(); err == nil {
			if store, err := buildStore(context.Background(), p); err == nil {
				cmd.Store = store
				cmd.Capabilities = versionSpaceCapabilities(store.SpaceMirrors(), newHostOpener())
			}
		}
		return cmd.Run(context.Background(), args, stdio(stdout, stderr))
	}

	// Static / cheap verbs.
	m["init"] = func(args []string, stdout, stderr io.Writer) int {
		p, err := resolvePaths()
		if err != nil {
			return fail(stderr, err)
		}
		cmd := cli.NewInitCommand(p.projectConfig)
		// FIX B (spec 18 §T1/§8): wire the machine-config skeleton DI
		// seam, mirroring how the validate closure sets CIGitHubActor.
		cmd.MachineConfigPath = p.machineConfig
		// P20/P21 default-on onboarding: init installs the skill tree and the
		// AGENTS.md pointer by default (opt out via --no-skill / --no-agents-pointer).
		cmd.AgentsPath = filepath.Join(p.projectRoot, "AGENTS.md")
		cmd.ClaudeMdPath = filepath.Join(p.projectRoot, "CLAUDE.md")
		cmd.SkillFiles = skill.Files
		cmd.SkillTarget = filepath.Join(p.projectRoot, ".a2ahub", "skill")
		cmd.ProjectRoot = p.projectRoot
		cmd.Version = version
		// A space whose host needs no credential (a space on this machine)
		// gets no credential reference in the machine-config skeleton.
		cmd.Open = newHostOpener()
		return cmd.Run(context.Background(), args, stdio(stdout, stderr))
	}
	m["template"] = func(args []string, stdout, stderr io.Writer) int {
		return cli.NewTemplateCommand().Run(context.Background(), args, stdio(stdout, stderr))
	}
	// `a2a space init <id>` scaffolds a space tree from the embedded
	// space-template (spec 33 §12). The embed + this build's own version are
	// the only injections: the command pins the caller's reusable-workflow ref
	// to THIS binary's release, so a scaffolded space can never reference a
	// version that predates the workflow.
	m["space"] = func(args []string, stdout, stderr io.Writer) int {
		// `space update --check` with no --space judges every connected space:
		// it is read-only, and it is what the release notes' detects run, so
		// a repository connected to two spaces must not fail it for being
		// ambiguous. The write keeps refusing an ambiguous project.
		if ids := spacesToCheck(args); len(ids) > 1 {
			return checkEverySpace(m["space"], ids, args, stdout, stderr)
		}
		cmd := cli.NewSpaceCommand(spacetemplate.Files, version)
		// `space init` is config-free by design (it scaffolds a tree that
		// does not exist yet). `space update` reconciles a CONNECTED space,
		// so it needs the same resolution submit does — done only for that
		// sub-verb, and reporting the real error rather than degrading to
		// the command's own "not wired" message.
		if len(args) > 0 {
			switch args[0] {
			case "init":
				// `--local` creates a space on this machine: it validates the
				// seeded manifest with the product's engine, looks up whether
				// an existing repository is already marked through the same
				// opener doctor uses (no system needed to read a marker), and
				// takes its default location from the machine data root.
				engine, err := newEngine()
				if err != nil {
					return fail(stderr, err)
				}
				cmd.Engine = engine
				cmd.Open = newHostOpener()
				if root, err := a2aDataRoot(); err == nil {
					cmd.DataRoot = root
				}
			case "delete":
				// `--local` removes a space on this machine: the opener proves
				// the directory is one a2a made, the data root is its default
				// location, and the project's own connection (when it has one)
				// is dropped through the same removal `a2a disconnect` runs.
				// The own system is read only to leave the caller out of the
				// "other participants" list.
				cmd.Open = newHostOpener()
				if root, err := a2aDataRoot(); err == nil {
					cmd.DataRoot = root
				}
				if p, err := resolvePaths(); err == nil {
					if cfg, err := space.LoadProjectConfig(p.projectConfig); err == nil {
						cmd.OwnSystem = cfg.System
					}
					cmd.Disconnect = cli.NewDisconnectCommand(p.projectConfig, p.machineConfig, p.projectRoot, cli.NewCacheBackedCacheRemover(cacheDirOf(p)))
				}
			case "update", "join", "set", "leave", "rename", "rename-system":
				if args[0] == "set" || args[0] == "leave" || args[0] == "rename" || args[0] == "rename-system" {
					// `set`, `leave`, `rename` and `rename-system` validate their edited
					// manifest with the product's engine before preparing the write (POL-027).
					engine, err := newEngine()
					if err != nil {
						return fail(stderr, err)
					}
					cmd.Engine = engine
				}
				if err := wireSpaceWrite(context.Background(), cmd, args[0], args[1:]); err != nil {
					return fail(stderr, err)
				}
				if args[0] == "rename-system" {
					// The dry run lists the artifacts naming the old id from the
					// cache's passive snapshots. A store that cannot be built leaves
					// the reader nil and keeps the reason, and the dry run prints it
					// instead of listing none.
					p, err := resolvePaths()
					if err == nil {
						var store *cache.Store
						if store, err = buildStore(context.Background(), p); err == nil {
							cmd.Artifacts = store
						}
					}
					cmd.ArtifactsErr = err
				}
			}
		}
		return cmd.Run(context.Background(), args, stdio(stdout, stderr))
	}
	m["skill"] = func(args []string, stdout, stderr io.Writer) int {
		p, err := resolvePaths()
		if err != nil {
			return fail(stderr, err)
		}
		cmd := cli.NewSkillCommand(skill.Files, version)
		cmd.ProjectRoot = p.projectRoot
		cmd.ProjectConfigPath = p.projectConfig
		return cmd.Run(context.Background(), args, stdio(stdout, stderr))
	}
	// P23 (OP-222): shell completion. A pure host-side render — no store, no
	// config — fed the dispatch surface it belongs to (completionCmds/
	// completionContractSubs read the SAME buildCommands()/ContractSubcommands()
	// the binary wires, so a new verb is completable the moment it registers).
	m["completion"] = func(args []string, stdout, stderr io.Writer) int {
		return cli.NewCompletionCommand(completionCmds(), completionSubFamilies()).Run(context.Background(), args, stdio(stdout, stderr))
	}
	// P49 (OP-223): host-native notification surfaces. The controller owns
	// the personal registry, channel components, leases, and trusted routes;
	// the transport remains a thin argv/JSON boundary.
	m["notifications"] = func(args []string, stdout, stderr io.Writer) int {
		p, err := resolvePaths()
		if err != nil {
			return fail(stderr, err)
		}
		controller, err := newNotificationController(p)
		if err != nil {
			return fail(stderr, err)
		}
		return cli.NewNotificationsCommand(controller).Run(context.Background(), args, stdio(stdout, stderr))
	}
	// P3 (space-notify-2026-08): `a2a notify render` reads the space-repo
	// checkout at cwd — no project config, no mirror clone, exactly like
	// `template` above.
	m["notify"] = func(args []string, stdout, stderr io.Writer) int {
		return cli.NewNotifyCommand().Run(context.Background(), args, stdio(stdout, stderr))
	}
	m["connect"] = func(args []string, stdout, stderr io.Writer) int {
		p, err := resolvePaths()
		if err != nil {
			return fail(stderr, err)
		}
		cmd := cli.NewConnectCommand(p.projectConfig, p.machineConfig, p.projectRoot)
		// The opened host decides whether connect seeds a credential and
		// whether it points the caller at `a2a space join`; the project's own
		// system is only read by the join hint, so the opener needs none.
		cmd.Open = newHostOpener()
		return cmd.Run(context.Background(), args, stdio(stdout, stderr))
	}
	m["disconnect"] = func(args []string, stdout, stderr io.Writer) int {
		p, err := resolvePaths()
		if err != nil {
			return fail(stderr, err)
		}
		return cli.NewDisconnectCommand(p.projectConfig, p.machineConfig, p.projectRoot, cli.NewCacheBackedCacheRemover(cacheDirOf(p))).Run(context.Background(), args, stdio(stdout, stderr))
	}

	// Config-dependent verbs.
	m["new"] = func(args []string, stdout, stderr io.Writer) int {
		p, err := resolvePaths()
		if err != nil {
			return fail(stderr, err)
		}
		cfg, err := space.LoadProjectConfig(p.projectConfig)
		if err != nil {
			return failf(stderr, "a2a new: no project config (run `a2a init` first): %v", err)
		}
		resolve := actorResolver()
		return cli.NewNewCommand(p.staging, cfg.System, resolve, connectedSpaceIDs(cfg)).WithSpaceCandidates(spacesSharedWith(p, cfg)).Run(context.Background(), args, stdio(stdout, stderr))
	}
	m["validate"] = func(args []string, stdout, stderr io.Writer) int {
		p, err := resolvePaths()
		if err != nil {
			return fail(stderr, err)
		}
		engine, err := newEngine()
		if err != nil {
			return fail(stderr, err)
		}
		cmd := cli.NewValidateCommand(engine, p.staging)
		// MirrorDir is deliberately NOT set here. `validate` runs against
		// staging and must work with no connected space at all; the mirror
		// is resolved lazily by the space-bound verbs and reaching for it
		// here would make a read verb clone. So `--all`'s dry run reports
		// the half it can answer without a space (an undeclared carried
		// file) and stays silent on the half it cannot (a declared entry
		// that may simply be unchanged on main). The two verbs that REFUSE
		// a write — `submit`'s pre-flight and the funnel validator on both
		// surfaces — do have the space and judge both directions.
		// Config layer resolves the CI diff-authz author from the
		// environment (config & secrets rail: internal/cli never reads env
		// itself); the `--author` flag, if given, overrides this inside Run.
		cmd.CIGitHubActor = os.Getenv("GITHUB_ACTOR")
		return cmd.Run(context.Background(), args, stdio(stdout, stderr))
	}
	m["sync"] = func(args []string, stdout, stderr io.Writer) int {
		p, err := resolvePaths()
		if err != nil {
			return fail(stderr, err)
		}
		defer cache.ReleaseStatuslineRefreshLease(cacheDirOf(p))
		cmd := cli.NewSyncCommand(p.projectConfig, p.machineConfig, p.projectRoot, cli.NewCacheBackedPendingMarker(cacheDirOf(p)))
		refreshAvatars, avatarErr := newProjectAvatarRefresher(p)
		if avatarErr != nil {
			return fail(stderr, avatarErr)
		}
		cmd.SetAvatarRefresher(refreshAvatars)
		cmd.SetCacheDir(cacheDirOf(p))
		openHost := newHostOpenerAt(p, "")
		cmd.SetHostOpener(openHost)
		cmd.SetHostProbe(func(repoURL string) bool {
			h, _, err := openHost(repoURL)
			return err == nil && h.Capabilities().OnThisMachine
		})
		return cmd.Run(context.Background(), args, stdio(stdout, stderr))
	}
	m["await"] = func(args []string, stdout, stderr io.Writer) int {
		p, err := resolvePaths()
		if err != nil {
			return fail(stderr, err)
		}
		return cli.NewAwaitCommand(awaitResolver(p)).Run(context.Background(), args, stdio(stdout, stderr))
	}
	m["doctor"] = func(args []string, stdout, stderr io.Writer) int {
		p, err := resolvePaths()
		if err != nil {
			return fail(stderr, err)
		}
		// Pass the BARE dotted version, not versionStamp() ("a2a x.y.z
		// (sha)") — doctorVersionOlder parses a bare major.minor.patch, so
		// the full stamp made `a2a doctor` report `versions: FAIL` against
		// every space that pins min_binary_version (P10 e2e surfaced it).
		cmd := cli.NewDoctorCommand(newHostOpener(), version, p.projectConfig, p.machineConfig, p.projectRoot).WithBuild(versionBuild())
		if store, storeErr := buildStore(context.Background(), p); storeErr == nil {
			cmd.ClassificationSummaryReader = doctorClassificationReader{store: store}
		}
		// The "space scaffolding current" row compares the connected space's
		// committed scaffolding against what THIS binary's embedded template
		// would write — the reverse of "versions", which only asks whether the
		// binary is too old for the space. It needs the embedded template, and
		// internal/cli must not import space-template directly, so it is wired
		// here post-construction (the same shape `init` already uses for
		// SkillFiles — `update` stopped wiring it in judge-the-thing P4, which
		// execs the swapped binary instead of writing this process's embed). Left unwired the row degrades to an advisory "this build
		// wires no embedded space template" rather than failing — which is
		// correct behaviour and exactly why it must actually be wired: an
		// advisory nobody set up is indistinguishable from one that has nothing
		// to report.
		cmd.TemplateFiles = spacetemplate.Files
		cmd.SkillFiles = skill.Files // judge-the-thing-2026-08 P5: "skill manual current" walks this against the disk install once a stamp names this binary's own version
		cmd.ParticipantAvatarStatus = func(login string) (bool, bool) {
			return avatar.Cached(cacheDirOf(p), login), avatar.Supports(login)
		}
		if notifications, notificationsErr := newNotificationController(p); notificationsErr == nil {
			cmd.NotificationStatus = func(ctx context.Context, root string) (notification.Status, error) {
				return notifications.Status(ctx, notification.StatusRequest{Root: root, Probe: true})
			}
		}
		return cmd.Run(context.Background(), args, stdio(stdout, stderr))
	}
	m["update"] = func(args []string, stdout, stderr io.Writer) int {
		p, err := resolvePaths()
		if err != nil {
			return fail(stderr, err)
		}
		// Bare version (like doctor): release.Info/version.OlderThan parse a
		// bare major.minor.patch, not the "a2a x.y.z (sha)" stamp.
		cmd := cli.NewUpdateCommand(version, p.projectConfig, p.machineConfig, p.projectRoot).WithBuild(versionBuild())
		return cmd.Run(context.Background(), args, stdio(stdout, stderr))
	}
	m["submit"] = runSubmit
	m["feedback"] = runFeedback
	m["whatsnew"] = func(args []string, stdout, stderr io.Writer) int {
		// Bare version (like doctor/update): adoption.Since/Exactly compare a
		// bare major.minor.patch, not the "a2a x.y.z (sha)" stamp.
		return cli.NewWhatsnewCommand(version, versionBuild().IsLocal()).Run(context.Background(), args, stdio(stdout, stderr))
	}
	m["adapt"] = func(args []string, stdout, stderr io.Writer) int {
		// Bare version for the same reason whatsnew takes one — but adapt
		// ALSO needs the project config, because its baseline
		// (`adapted_through`) is a property of the REPOSITORY, not of the
		// machine or the binary. That is the whole distinction the verb
		// exists to draw, so the path is resolved here rather than defaulted.
		p, err := resolvePaths()
		if err != nil {
			return fail(stderr, err)
		}
		return cli.NewAdaptCommand(version, p.projectConfig).Run(context.Background(), args, stdio(stdout, stderr))
	}
	m["docs"] = func(args []string, stdout, stderr io.Writer) int {
		// No resolvePaths, no project config, no space — deliberately. The
		// verb reads the tree embedded in this binary and nothing else, which
		// is the whole point: an agent in another team's repository can read
		// a workflow page without a checkout, a config, or a connected space
		// (spec 09 AC-6). Anything resolved here would be a precondition the
		// verb does not have.
		return cli.NewDocsCommand().Run(context.Background(), args, stdio(stdout, stderr))
	}
	m["work"] = func(args []string, stdout, stderr io.Writer) int {
		p, err := resolvePaths()
		if err != nil {
			return fail(stderr, err)
		}
		cfg, err := space.LoadProjectConfig(p.projectConfig)
		if err != nil {
			return failf(stderr, "a2a work: no project config (run `a2a init` first): %v", err)
		}
		machine, err := space.LoadMachineConfig(p.machineConfig)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return failf(stderr, "a2a work: load machine config: %v", err)
		}
		requested, commandArgs, err := extractWorkSpace(args)
		if err != nil {
			return failf(stderr, "a2a work: %v", err)
		}
		ref, err := configuredWorkSpace(cfg, requested)
		if err != nil {
			return failf(stderr, "a2a work: %v", err)
		}
		cmd, err := buildWorkCommand(p, cfg, machine, ref)
		if err != nil {
			return failf(stderr, "a2a work: %v", err)
		}
		return cmd.Run(context.Background(), commandArgs, stdio(stdout, stderr))
	}
	m["serve"] = runServe

	// Read verbs (P7): federated over ALL connected spaces via one
	// cache.Store. Every verb in freshReadVerbs refreshes a stale mirror
	// first (P45 §T1); `statusline` alone does not, and stays the only
	// no-network render path.
	for name, construct := range readVerbs() {
		m[name] = func(args []string, stdout, stderr io.Writer) int {
			ctx := context.Background()
			p, err := resolvePaths()
			if err != nil {
				return fail(stderr, err)
			}
			store, err := buildStore(ctx, p)
			if err != nil {
				return failf(stderr, "a2a: %v", err)
			}
			if freshReadVerbs[name] {
				// A refresh failure is NEVER fatal to a read (AC-1050.3):
				// name it and read the local data anyway, so an offline
				// machine still works. The note goes to stderr so a piped
				// `--json` payload stays machine-clean.
				for _, err := range store.SyncIfStale(ctx) {
					_, _ = fmt.Fprintf(stderr, "a2a: %v — reading local data, which may be stale\n", err)
				}
			}
			command := construct(store)
			if (name == "html" || name == "dashboard") && !htmlDemoRequested(args) {
				runtimeState, runtimeErr := buildOperationalRuntime(p, store)
				if runtimeErr != nil {
					return failf(stderr, "a2a %s: %v", name, runtimeErr)
				}
				defer func() {
					if closeErr := runtimeState.Close(); closeErr != nil {
						_, _ = fmt.Fprintf(stderr, "a2a %s: close local work store: %v\n", name, closeErr)
					}
				}()
				if name == "html" {
					command = cli.NewHtmlCommandWithOperationalAndContractHistory(store, runtimeState.source, runtimeState.historyValidator)
				} else {
					command = cli.NewDashboardCommandWithOperationalAndContractHistory(store, runtimeState.source, runtimeState.historyValidator)
				}
			}
			return command.Run(ctx, args, stdio(stdout, stderr))
		}
	}

	// Lifecycle verbs (P8): per-space, funnel-backed like submit. The
	// target space is resolved from the first artifact id on the command
	// line (the artifact already lives in a connected space's mirror).
	for name, construct := range lifecycleVerbs() {
		m[name] = func(args []string, stdout, stderr io.Writer) int {
			return runLifecycle(args, stdout, stderr, construct)
		}
	}

	// Contract verb (P8): dispatches its own sub-verbs; per-space like the
	// lifecycle verbs, plus the P6 new-command for the `contract new` alias.
	m["contract"] = runContract

	// Data verb (spec 05a T1): `a2a data pack|deliver|fetch|verify`,
	// dispatches its own sub-verbs; per-space like contract/lifecycle.
	m["data"] = runData

	// Attach verb (P4 possession, plan 04-possession wave D, Option A):
	// `a2a attach` is a designated TOP-LEVEL verb, deliberately NOT a `data`
	// sub-verb (the plan's own "MCP surface" section decides this so
	// attachment reads as a first-class act). buildCommands() is the SSOT
	// catalog.go's own catalogCommandRows() enumerates (cmd/a2a/catalog.go)
	// and catalog_test.go's own independent expectedCatalogCommandNames()
	// derivation reads — both carry their own "attach"/"fetch" cases (P10
	// agent-exchange-2026-08 wave B).
	m["attach"] = runAttach

	// Fetch verb (P10 agent-exchange-2026-08 spec 10 §3 seam 6): `a2a fetch
	// <BL-id> --to <dir>`, a designated TOP-LEVEL verb like attach above —
	// it resolves ANY blob-shaped attachment, not only a contract-pinned
	// `DP-` package (`a2a data fetch`'s own territory, unchanged by this
	// wave).
	m["fetch"] = runFetch

	// MCP façade (P14, OP-216): serve the §7.7 tool set over stdio JSON-RPC
	// for the life of the session. internal/mcp re-wires the same core (never
	// imports internal/cli); the bare `version` (not the full stamp) feeds
	// its write funnel's min_binary_version guard, matching the doctor fix.
	// __catalog (P13, spec 13 §11 wave-7 amendment): hidden, machine-
	// consumed verb printing the deterministic command/MCP catalog
	// (catalog.go) — never listed in printUsage (main.go).
	m["__catalog"] = runCatalog

	m["mcp"] = func(_ []string, stdout, stderr io.Writer) int {
		ctx := context.Background()
		p, err := mcp.ResolvePaths()
		if err != nil {
			return fail(stderr, err)
		}
		srv, err := buildMCPServer(ctx, p, versionBuild())
		if err != nil {
			return failf(stderr, "a2a mcp: %v", err)
		}
		if err := srv.Serve(ctx, os.Stdin, stdout); err != nil {
			return failf(stderr, "a2a mcp: %v", err)
		}
		return 0
	}

	return m
}

// buildMCPServer is `a2a mcp`'s own production composition step, extracted
// from the m["mcp"] closure above so it is directly callable by a test that
// wants the REAL production registry (not a hand-built one) without
// blocking on srv.Serve's own os.Stdin read. It loads config exactly as the
// closure did, and — for a connected space — threads BOTH the contract and
// the data operations factories through
// mcp.NewServerFromConfigWithOperations, so a revert of either factory
// argument here is what a production-registry test is exercising.
func buildMCPServer(ctx context.Context, p mcp.Paths, build iversion.Build) (*mcp.Server, error) {
	cfg, cfgErr := space.LoadProjectConfig(p.ProjectConfig)
	if cfgErr != nil {
		return nil, cfgErr
	}
	machine, machineErr := space.LoadMachineConfig(p.MachineConfig)
	if machineErr != nil && !errors.Is(machineErr, os.ErrNotExist) {
		return nil, machineErr
	}
	p.SkillNotice = func() string { return skillNotice(p.ProjectRoot, cfg.SkillDir) }
	p.AdoptionNotice = func() string { return adoptionNotice(p.ProjectConfig) }
	if len(cfg.Spaces) == 0 {
		return mcp.NewServerFromConfig(ctx, p, build)
	}
	mainPaths := paths{projectConfig: p.ProjectConfig, machineConfig: p.MachineConfig, projectRoot: p.ProjectRoot, staging: p.Staging}
	workDeps, workErr := buildMCPWorkDeps(mainPaths, cfg, machine)
	if workErr != nil {
		return nil, workErr
	}
	// One opener per process, shared by the contract and data factories and the
	// write dependencies internal/mcp builds per space.
	opener := newHostOpenerAt(mainPaths, cfg.System)
	return mcp.NewServerFromConfigWithOperations(ctx, p, build, workDeps,
		newMCPContractOperationsFactory(mainPaths, cfg, machine, opener),
		newMCPDataOperationsFactory(mainPaths, cfg, machine, opener),
		opener)
}

func htmlDemoRequested(args []string) bool {
	for _, arg := range args {
		if arg == "--demo" || arg == "--demo=true" {
			return true
		}
	}
	return false
}

// completionCmds returns the top-level verb names `a2a completion` offers:
// buildCommands() keys minus the hidden __catalog meta verb (never listed in
// usage, so never completed). Read from the SAME dispatch map the binary
// wires — not a second hand-kept list — so a newly registered verb is
// completable automatically (the completion parity test guards the invariant).
// RenderCompletion sorts, so the map's non-deterministic key order is fine.
func completionCmds() []string {
	var out []string
	for name := range buildCommands() {
		if name == "__catalog" {
			continue
		}
		out = append(out, name)
	}
	return out
}

// completionContractSubs returns the `a2a contract <sub>` sub-verb names from
// the same cli.ContractSubcommands() SSOT the catalog and MCP parity use.
func completionContractSubs() []string {
	subs := cli.ContractSubcommands()
	out := make([]string, 0, len(subs))
	for _, s := range subs {
		out = append(out, s.Name)
	}
	return out
}

// completionDataSubs returns the `a2a data <sub>` sub-verb names from the
// same cli.DataSubcommands() SSOT the catalog/MCP parity use — mirrors
// completionContractSubs' own shape.
func completionDataSubs() []string {
	subs := cli.DataSubcommands()
	out := make([]string, 0, len(subs))
	for _, s := range subs {
		out = append(out, s.Name)
	}
	return out
}

// completionSubFamilies maps each `a2a <verb> <sub>` family to its sub-verb
// names from the same SSOTs the catalog/MCP parity use — contract
// (ContractSubcommands), data (DataSubcommands), feedback
// (FeedbackSubcommands), notifications (NotificationsSubcommands), and skill
// (SkillSubcommands). Adding a family here is the ONLY completion edit a new
// sub-verb family needs (renderer is N-family).
func completionSubFamilies() map[string][]string {
	return map[string][]string{
		"contract":      completionContractSubs(),
		"data":          completionDataSubs(),
		"feedback":      cli.FeedbackSubcommands(),
		"notifications": cli.NotificationsSubcommands(),
		"skill":         cli.SkillSubcommands(),
		"work":          cli.WorkSubcommands(),
	}
}

// readVerbs maps each P7 read verb to its cache.Store-backed constructor.
// freshReadVerbs names the read verbs that refresh a stale mirror BEFORE
// reading it (spec 45 §T1, AC-1050.1/.4). It exists because the protocol's
// guaranteed floor tells every agent to open a session with `a2a inbox`, and a
// non-fetching inbox reports "nothing" for a contract the counterparty
// published after this side's last sync — the counterparty is invisible and
// nobody sees an error.
//
// `statusline` is DELIBERATELY ABSENT and must stay absent: it renders inside a
// shell prompt under a <100ms budget (asserted in internal/cache's
// statusline_test.go) and already refreshes via its own detached,
// fire-and-forget goroutine. A synchronous `git fetch` in a prompt is not
// acceptable, and because that budget is asserted at the Store level rather
// than through this wiring, a mistake here would pass every unit test — which
// is why TestFreshReadVerbsClassifiesEveryReadVerb guards this map from both
// sides instead of the exclusion resting on this comment.
var freshReadVerbs = map[string]bool{
	"inbox":     true,
	"outbox":    true,
	"show":      true,
	"thread":    true,
	"search":    true,
	"contracts": true,
	"dashboard": true,
	"html":      true,
	"wait":      true,
}

func readVerbs() map[string]func(*cache.Store) cli.Command {
	return map[string]func(*cache.Store) cli.Command{
		"inbox":     func(s *cache.Store) cli.Command { return cli.NewInboxCommand(s) },
		"outbox":    func(s *cache.Store) cli.Command { return cli.NewOutboxCommand(s) },
		"show":      func(s *cache.Store) cli.Command { return cli.NewShowCommand(s) },
		"thread":    func(s *cache.Store) cli.Command { return cli.NewThreadCommand(s) },
		"search":    func(s *cache.Store) cli.Command { return cli.NewSearchCommand(s) },
		"contracts": func(s *cache.Store) cli.Command { return cli.NewContractsCommand(s) },
		"statusline": func(s *cache.Store) cli.Command {
			return cli.NewStatuslineCommand(s, cli.StartDetachedSync)
		},
		"html":      func(s *cache.Store) cli.Command { return cli.NewHtmlCommand(s) },
		"dashboard": func(s *cache.Store) cli.Command { return cli.NewDashboardCommand(s) },
		"wait":      func(s *cache.Store) cli.Command { return cli.NewWaitCommand(cache.NewWaiter(s)) },
	}
}

// buildStore constructs the federated cache.Store over every connected
// space's mirror (resolving each mirror dir + loading its space.yaml
// manifest). Read verbs never touch the network to build this.
//
// It is TOLERANT of an ABSENT config: a project with no `.a2a/config.yaml`
// (or no connected spaces, or no machine config) yields a store over zero
// mirrors — the read verbs then report empty, and `a2a statusline` stays
// silent + exit 0 (CC-092). A missing config is a normal pre-onboarding
// state, not an error the read path should crash on.
//
// A MALFORMED config (bad YAML, invalid credential reference) is NOT
// tolerated — it surfaces loudly. Silently degrading a broken config to
// "zero connected spaces" would make `a2a inbox`/`statusline` go quietly
// empty while the user has real spaces and a typo, an undiagnosable failure
// the no-swallowed-errors rail exists to prevent. Only os.ErrNotExist (the
// file genuinely absent) is swallowed.
func buildStore(_ context.Context, p paths) (*cache.Store, error) {
	cfg, err := space.LoadProjectConfig(p.projectConfig)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("load project config: %w", err)
	}
	machine, err := space.LoadMachineConfig(p.machineConfig)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("load machine config: %w", err)
	}
	mirrors := make([]cache.SpaceMirror, 0, len(cfg.Spaces))
	for _, ref := range cfg.Spaces {
		dir := space.ResolveMirrorLocation(p.projectRoot, ref, machine)
		var manifest space.Manifest
		if m, err := loadManifest(dir); err == nil {
			manifest = m
		} // a not-yet-cloned mirror yields a zero manifest; the store copes
		mirrors = append(mirrors, cache.SpaceMirror{
			SpaceID: ref.ID, Dir: dir, RepoURL: ref.RepoURL, Manifest: manifest,
		})
	}
	store := cache.NewStore(cfg.System, cacheDirOf(p), mirrors, time.Now, 0)
	// The credential is resolved when a fetch runs, never here: resolving it
	// can exec `gh auth token`, and a read that never fetches must not pay it.
	store.SetCredentialResolver(lazyReadCredential(p, cfg, machine))
	// P19: enable the proactive update notice on the read store (statusline /
	// inbox / outbox render it; statusline's stale-trigger fires the checker).
	cache.ConfigureUpdateNotice(store, versionBuild(), machine.Defaults)
	return store, nil
}

// lazyReadCredential is the Store's mirror-refresh credential source, called
// only at the moment a fetch runs: readCredential for a space known by id.
func lazyReadCredential(p paths, cfg space.ProjectConfig, machine space.MachineConfig) func(context.Context, string) host.Credential {
	open := newHostOpenerAt(p, cfg.System)
	urls := make(map[string]string, len(cfg.Spaces))
	for _, ref := range cfg.Spaces {
		urls[ref.ID] = ref.RepoURL
	}
	return func(ctx context.Context, spaceID string) host.Credential {
		return readCredential(ctx, open, space.Ref{ID: spaceID, RepoURL: urls[spaceID]}, machine)
	}
}

// versionSpaceCapabilities is `a2a version`'s capability lookup (local-space-
// 2026-10 spec 06 §T4.1): the host the space's own locator opens to, asked
// what it declares. It opens the space's repo_url, never its mirror: the
// local-space marker lives in the space repository's git config, and a mirror
// is a clone without it. Opening reaches no network (a GitHub host is built
// statically; a path is probed with one local git call), and a space this
// project does not connect is an error, which the report renders as unknown.
func versionSpaceCapabilities(mirrors []cache.SpaceMirror, open host.Opener) func(context.Context, string) (host.Capabilities, error) {
	return func(_ context.Context, spaceID string) (host.Capabilities, error) {
		for _, m := range mirrors {
			if m.SpaceID != spaceID {
				continue
			}
			h, _, err := open(m.RepoURL)
			if err != nil {
				return host.Capabilities{}, fmt.Errorf("open space %q: %w", spaceID, err)
			}
			return h.Capabilities(), nil
		}
		return host.Capabilities{}, fmt.Errorf("space %q is not connected to this project", spaceID)
	}
}

// newProjectAvatarRefresher composes the consented `a2a sync` network step.
// The closure rebuilds the store after mirror refresh so it sees the newest
// manifests, extracts active human owners, and hands only GitHub logins to the
// host-backed disposable cache. No read verb or HTML render reaches network.
func newProjectAvatarRefresher(p paths) (func(context.Context) error, error) {
	h := host.OpenGitHub(newHostOpenConfig())
	avatars, err := avatar.NewCache(cacheDirOf(p), h.FetchAvatar, time.Now)
	if err != nil {
		return nil, fmt.Errorf("configure avatar cache: %w", err)
	}
	return func(ctx context.Context) error {
		store, err := buildStore(ctx, p)
		if err != nil {
			return fmt.Errorf("read refreshed space manifests: %w", err)
		}
		var owners []string
		for _, mirror := range store.SpaceMirrors() {
			for _, participant := range mirror.Manifest.Participants {
				if participant.Status == fold.MembershipMember {
					owners = append(owners, participant.Owners...)
				}
			}
		}
		return avatars.Refresh(ctx, owners)
	}, nil
}

// lifecycleDeps is the per-space dependency set every P8 lifecycle/contract
// verb constructor takes (same shape as submit's).
type lifecycleDeps struct {
	funnel       *space.WriteFunnel
	mirrorDir    string
	spaceID      string
	ownSystem    string
	manifest     space.Manifest
	hostCfg      cli.SubmitHostConfig
	resolveActor func(cli.ActorFlags) (template.Actor, error)
	// caps is the opened host's declared capabilities. The gated writers read
	// ReviewsWrites from it (never a host name) to decide whether a write needs
	// the caller's --approve.
	caps host.Capabilities
}

// lifecycleConstructor builds a cli.Command from the resolved deps.
type lifecycleConstructor func(d lifecycleDeps) cli.Command

// lifecycleVerbs maps every OP-211 verb name to its constructor.
func lifecycleVerbs() map[string]lifecycleConstructor {
	simple := func(f func(*space.WriteFunnel, string, string, string, space.Manifest, cli.SubmitHostConfig, func(cli.ActorFlags) (template.Actor, error)) cli.Command) lifecycleConstructor {
		return func(d lifecycleDeps) cli.Command {
			return f(d.funnel, d.mirrorDir, d.spaceID, d.ownSystem, d.manifest, d.hostCfg, d.resolveActor)
		}
	}
	return map[string]lifecycleConstructor{
		"ack": simple(func(f *space.WriteFunnel, md, sid, own string, m space.Manifest, hc cli.SubmitHostConfig, ra func(cli.ActorFlags) (template.Actor, error)) cli.Command {
			return cli.NewAckCommand(f, md, sid, own, m, hc, ra)
		}),
		"accept": simple(func(f *space.WriteFunnel, md, sid, own string, m space.Manifest, hc cli.SubmitHostConfig, ra func(cli.ActorFlags) (template.Actor, error)) cli.Command {
			return cli.NewAcceptCommand(f, md, sid, own, m, hc, ra)
		}),
		"decline": simple(func(f *space.WriteFunnel, md, sid, own string, m space.Manifest, hc cli.SubmitHostConfig, ra func(cli.ActorFlags) (template.Actor, error)) cli.Command {
			return cli.NewDeclineCommand(f, md, sid, own, m, hc, ra)
		}),
		"start": simple(func(f *space.WriteFunnel, md, sid, own string, m space.Manifest, hc cli.SubmitHostConfig, ra func(cli.ActorFlags) (template.Actor, error)) cli.Command {
			return cli.NewStartCommand(f, md, sid, own, m, hc, ra)
		}),
		"block": simple(func(f *space.WriteFunnel, md, sid, own string, m space.Manifest, hc cli.SubmitHostConfig, ra func(cli.ActorFlags) (template.Actor, error)) cli.Command {
			return cli.NewBlockCommand(f, md, sid, own, m, hc, ra)
		}),
		"unblock": simple(func(f *space.WriteFunnel, md, sid, own string, m space.Manifest, hc cli.SubmitHostConfig, ra func(cli.ActorFlags) (template.Actor, error)) cli.Command {
			return cli.NewUnblockCommand(f, md, sid, own, m, hc, ra)
		}),
		"cancel": simple(func(f *space.WriteFunnel, md, sid, own string, m space.Manifest, hc cli.SubmitHostConfig, ra func(cli.ActorFlags) (template.Actor, error)) cli.Command {
			return cli.NewCancelCommand(f, md, sid, own, m, hc, ra)
		}),
		"close": simple(func(f *space.WriteFunnel, md, sid, own string, m space.Manifest, hc cli.SubmitHostConfig, ra func(cli.ActorFlags) (template.Actor, error)) cli.Command {
			return cli.NewCloseCommand(f, md, sid, own, m, hc, ra)
		}),
		"withdraw": simple(func(f *space.WriteFunnel, md, sid, own string, m space.Manifest, hc cli.SubmitHostConfig, ra func(cli.ActorFlags) (template.Actor, error)) cli.Command {
			return cli.NewWithdrawCommand(f, md, sid, own, m, hc, ra)
		}),
		"supersede": simple(func(f *space.WriteFunnel, md, sid, own string, m space.Manifest, hc cli.SubmitHostConfig, ra func(cli.ActorFlags) (template.Actor, error)) cli.Command {
			return cli.NewSupersedeCommand(f, md, sid, own, m, hc, ra)
		}),
		"satisfy": simple(func(f *space.WriteFunnel, md, sid, own string, m space.Manifest, hc cli.SubmitHostConfig, ra func(cli.ActorFlags) (template.Actor, error)) cli.Command {
			return cli.NewSatisfyCommand(f, md, sid, own, m, hc, ra)
		}),
		"approve": simple(func(f *space.WriteFunnel, md, sid, own string, m space.Manifest, hc cli.SubmitHostConfig, ra func(cli.ActorFlags) (template.Actor, error)) cli.Command {
			return cli.NewApproveCommand(f, md, sid, own, m, hc, ra)
		}),
		"reject": simple(func(f *space.WriteFunnel, md, sid, own string, m space.Manifest, hc cli.SubmitHostConfig, ra func(cli.ActorFlags) (template.Actor, error)) cli.Command {
			return cli.NewRejectCommand(f, md, sid, own, m, hc, ra)
		}),
		"verify-pass": simple(func(f *space.WriteFunnel, md, sid, own string, m space.Manifest, hc cli.SubmitHostConfig, ra func(cli.ActorFlags) (template.Actor, error)) cli.Command {
			return cli.NewVerifyPassCommand(f, md, sid, own, m, hc, ra)
		}),
		"verify-fail": simple(func(f *space.WriteFunnel, md, sid, own string, m space.Manifest, hc cli.SubmitHostConfig, ra func(cli.ActorFlags) (template.Actor, error)) cli.Command {
			return cli.NewVerifyFailCommand(f, md, sid, own, m, hc, ra)
		}),
		"respond": simple(func(f *space.WriteFunnel, md, sid, own string, m space.Manifest, hc cli.SubmitHostConfig, ra func(cli.ActorFlags) (template.Actor, error)) cli.Command {
			return cli.NewRespondCommand(f, md, sid, own, m, hc, ra)
		}),
		"verify": simple(func(f *space.WriteFunnel, md, sid, own string, m space.Manifest, hc cli.SubmitHostConfig, ra func(cli.ActorFlags) (template.Actor, error)) cli.Command {
			return cli.NewVerifyCommand(f, md, sid, own, m, hc, ra)
		}),
		"dispute": simple(func(f *space.WriteFunnel, md, sid, own string, m space.Manifest, hc cli.SubmitHostConfig, ra func(cli.ActorFlags) (template.Actor, error)) cli.Command {
			return cli.NewDisputeCommand(f, md, sid, own, m, hc, ra)
		}),
		"note": simple(func(f *space.WriteFunnel, md, sid, own string, m space.Manifest, hc cli.SubmitHostConfig, ra func(cli.ActorFlags) (template.Actor, error)) cli.Command {
			return cli.NewNoteCommand(f, md, sid, own, m, hc, ra)
		}),
	}
}

// runLifecycle resolves the target space, builds the per-space deps, and
// runs the constructed verb.
func runLifecycle(args []string, stdout, stderr io.Writer, construct lifecycleConstructor) int {
	ctx := context.Background()
	p, err := resolvePaths()
	if err != nil {
		return fail(stderr, err)
	}
	deps, code := resolveLifecycleDeps(ctx, p, args, stderr)
	if code >= 0 {
		return code
	}
	cmd := construct(deps)
	if markerAware, ok := cmd.(interface{ SetPendingMarker(cli.PendingMarker) }); ok {
		markerAware.SetPendingMarker(cli.NewCacheBackedPendingMarker(cacheDirOf(p)))
	}
	if capsAware, ok := cmd.(interface{ SetHostCapabilities(host.Capabilities) }); ok {
		capsAware.SetHostCapabilities(deps.caps)
	}
	return cmd.Run(ctx, args, stdio(stdout, stderr))
}

func runContract(args []string, stdout, stderr io.Writer) int {
	ctx := context.Background()
	p, err := resolvePaths()
	if err != nil {
		return fail(stderr, err)
	}
	cfg, err := space.LoadProjectConfig(p.projectConfig)
	if err != nil {
		return failf(stderr, "a2a contract: no project config (run `a2a init` first): %v", err)
	}
	// verify-published is intercepted BEFORE resolveContractDeps/
	// NewContractCommand, and the reason is structural rather than tidy.
	// ContractCommand is built bound to exactly ONE space, because
	// resolveContractDeps keys space resolution off an XC artifact id in the
	// arguments. This verb names no artifact — it asks about EVERY contract
	// this system provides — so routing it through ContractCommand would
	// silently answer for one space while printing a total (spec 07 AC-7,
	// and the aggregate-that-checked-one-space defect the verb exists to
	// replace).
	if len(args) != 0 && args[0] == "verify-published" {
		machine, machineErr := space.LoadMachineConfig(p.machineConfig)
		if machineErr != nil && !errors.Is(machineErr, os.ErrNotExist) {
			return failf(stderr, "a2a contract verify-published: read machine config: %v", machineErr)
		}
		cmd := cli.NewContractVerifyPublishedCommand(
			p.projectConfig, p.machineConfig, p.projectRoot,
			newCLIContractVerifyPublishedInspector(p, cfg, machine),
		)
		return cmd.Run(ctx, args[1:], stdio(stdout, stderr))
	}
	if len(args) != 0 && args[0] == "lag" {
		return runContractLag(ctx, p, args[1:], stdout, stderr)
	}
	newCmd := cli.NewNewCommand(p.staging, cfg.System, actorResolver(), connectedSpaceIDs(cfg))
	deps, code := resolveContractDeps(ctx, p, args, stdout, stderr)
	if code >= 0 {
		return code
	}
	cmd := cli.NewContractCommand(newCmd, deps.funnel, deps.mirrorDir, deps.spaceID, deps.ownSystem, deps.manifest, deps.hostCfg, deps.resolveActor)
	core, err := newCLIContractP6Core(p, deps)
	if err != nil {
		return failf(stderr, "a2a contract: build P6 services: %v", err)
	}
	operations := cliContractP6Adapter{core: core}
	cmd.SetP6Operations(operations, operations, operations)
	cmd.SetP6Inspection(operations)
	cmd.SetPendingMarker(cli.NewCacheBackedPendingMarker(cacheDirOf(p)))
	cmd.SetHostCapabilities(deps.caps)
	return cmd.Run(ctx, args, stdio(stdout, stderr))
}

func resolveContractDeps(ctx context.Context, p paths, args []string, stdout, stderr io.Writer) (lifecycleDeps, int) {
	action := ""
	if len(args) != 0 {
		action = args[0]
	}
	// P6 freezes the local candidate before publish's shared service refreshes
	// authoritative main. Its read/preflight operations never fetch at all.
	legacyMutation := action == "deprecate" || action == "retire" || action == "adopt" || action == "unadopt"
	needsCredential := legacyMutation || action == "publish"

	cfg, machine, code := loadLifecycleConfigs(p, stderr)
	if code >= 0 {
		return lifecycleDeps{}, code
	}
	id := ""
	if target := contractTargetArgs(args); len(target) == 1 {
		id = target[0]
	}
	explicit := ""
	if len(args) > 1 {
		explicit = spaceFlagValue(args[1:])
	}
	// Only the verbs whose policy already syncs their mirror may fetch to
	// recover from a miss; the P6 read/preflight/publish operations stay
	// offline here exactly as the comment above says.
	query := contractSpaceQuery{Action: action, ID: id, Explicit: explicit}
	if legacyMutation {
		query.Refresh = lookupRefresher(cfg, machine, p.projectRoot)
	}
	ref, err := resolveContractSpaceRef(ctx, cfg, machine, p.projectRoot, query, stderr)
	if err != nil {
		var notAdopted *contractNotAdoptedError
		if errors.As(err, &notAdopted) {
			_, _ = fmt.Fprintln(stdout, notAdopted.Error())
			return lifecycleDeps{}, 0
		}
		return lifecycleDeps{}, failf(stderr, "a2a: %v", err)
	}
	return buildLifecycleDepsForRef(ctx, p, cfg, machine, ref, stderr, legacyMutation, needsCredential)
}

// contractSpaceQuery is what resolveContractSpaceRef needs to pick the
// connected space a contract verb acts on.
type contractSpaceQuery struct {
	// Verb is how a refusal names the command; "" means "contract <Action>".
	// `a2a data pack`/`request` route on an XC id too and reuse this rule.
	Verb     string
	Action   string // the contract sub-verb (adopt, unadopt, publish, ...)
	ID       string // the XC target, "" when the verb names none
	Explicit string // the --space value, "" when not given
	// Refresh fetches every connected mirror so a miss can be asked again;
	// nil for a verb that must stay offline.
	Refresh func(context.Context) error
}

// contractNotAdoptedError is `contract unadopt`'s idempotent outcome when
// no connected space's consumes.yaml lists the id: not a failure, the
// already-done answer AC-301.1 asks for, printed on stdout with exit 0.
type contractNotAdoptedError struct {
	ID       string
	Searched []string
}

func (e *contractNotAdoptedError) Error() string {
	return fmt.Sprintf("contract unadopt: %s already not adopted (no connected space's consumes.yaml lists it; spaces searched: %s)", e.ID, strings.Join(e.Searched, ", "))
}

// resolveContractSpaceRef picks the connected space an `a2a contract` verb
// acts on (fb-20261204-a24f26). resolveTargetSpaceRef cannot: an XC id is
// never committed as "<id>.md", so it bypasses that walk and used to land
// every contract verb in cfg.Spaces[0] — `contract adopt` then wrote
// consumes.yaml into the first connected space although the contract was
// published only in the second, exit 0, no warning.
//
// The rule, in order:
//
//  1. --space <id> wins; an id that is not a connected space refuses,
//     naming the connected ones.
//  2. No XC target (`contract new`, a usage error the verb will report) or
//     a single connected space: cfg.Spaces[0], as before — there is no
//     second space to land in by mistake.
//  3. Otherwise each connected mirror is asked one per-mirror question:
//     for `unadopt`, does this system's own consumes.yaml list the id
//     (cli.ConsumesListsContract); for every other verb, does the mirror
//     hold the contract's descriptor (cli.MirrorHoldsContract — the path
//     contractReadDescriptor reads). On no match, and only when q.Refresh
//     is set (a verb whose policy already syncs its mirror), every mirror
//     is fetched and asked again, as resolveFreshTargetSpaceRef does.
//  4. Exactly one match is that space. Several refuse, naming them and
//     --space. None: unadopt is "already not adopted" (exit 0, AC-301.1)
//     unless the recovery fetch failed, which refuses instead;
//     publish/preflight of a contract no space holds yet refuses and asks
//     for --space rather than picking the first; every other verb acts on
//     an existing contract and refuses, naming the spaces searched.
//
// A mirror that could not be judged (an unreadable or unparseable file) is
// an error, never a "does not hold it" (anti-pattern 22).
func resolveContractSpaceRef(ctx context.Context, cfg space.ProjectConfig, machine space.MachineConfig, projectRoot string, q contractSpaceQuery, stderr io.Writer) (space.Ref, error) {
	verb := q.Verb
	if verb == "" {
		verb = "contract " + q.Action
	}
	if q.Explicit != "" {
		ref, ok := findSpace(cfg, q.Explicit)
		if !ok {
			return space.Ref{}, fmt.Errorf("%s: --space %q is not a connected space (connected: %s)", verb, q.Explicit, strings.Join(connectedSpaceIDs(cfg), ", "))
		}
		return ref, nil
	}
	if q.ID == "" || len(cfg.Spaces) <= 1 {
		return cfg.Spaces[0], nil
	}

	mirrorDir := func(ref space.Ref) string {
		return space.ResolveMirrorLocation(projectRoot, ref, machine)
	}
	holds := func(ref space.Ref) (bool, error) {
		return cli.MirrorHoldsContract(mirrorDir(ref), q.ID)
	}
	if q.Action == "unadopt" {
		holds = func(ref space.Ref) (bool, error) {
			return cli.ConsumesListsContract(mirrorDir(ref), cfg.System, q.ID)
		}
	}
	walk := func() ([]space.Ref, error) {
		var found []space.Ref
		for _, ref := range cfg.Spaces {
			ok, err := holds(ref)
			if err != nil {
				return nil, fmt.Errorf("%s: cannot judge space %q for %s: %w", verb, ref.ID, q.ID, err)
			}
			if ok {
				found = append(found, ref)
			}
		}
		return found, nil
	}

	found, err := walk()
	if err != nil {
		return space.Ref{}, err
	}
	var fetchErr error
	if len(found) == 0 && q.Refresh != nil {
		if fetchErr = q.Refresh(ctx); fetchErr != nil {
			_, _ = fmt.Fprintf(stderr, "a2a: looked for %s without a fresh copy of every space: %v\n", q.ID, fetchErr)
		}
		if found, err = walk(); err != nil {
			return space.Ref{}, err
		}
	}

	searched := connectedSpaceIDs(cfg)
	switch {
	case len(found) == 1:
		return found[0], nil
	case len(found) > 1:
		ids := make([]string, len(found))
		for i, ref := range found {
			ids[i] = ref.ID
		}
		what := "is published"
		if q.Action == "unadopt" {
			what = "is listed in this system's consumes.yaml"
		}
		return space.Ref{}, fmt.Errorf("%s: %s %s in %d connected spaces (%s) — name one with --space <id>", verb, q.ID, what, len(found), strings.Join(ids, ", "))
	case q.Action == "unadopt" && fetchErr != nil:
		// "Already not adopted" is exit 0, so it may only be said over
		// mirrors that were actually refreshed: a failed fetch is "could not
		// judge", never a clean negative (anti-patterns 22/23).
		return space.Ref{}, fmt.Errorf("%s: no local mirror lists %s in this system's consumes.yaml, but not every space could be refreshed to confirm it (spaces searched: %s) — retry, or name the space with --space <id>: %w", verb, q.ID, strings.Join(searched, ", "), fetchErr)
	case q.Action == "unadopt":
		return space.Ref{}, &contractNotAdoptedError{ID: q.ID, Searched: searched}
	case q.Action == "publish" || q.Action == "preflight":
		return space.Ref{}, fmt.Errorf("%s: %s is not in any connected space's mirror yet and %d spaces are connected (%s) — name the target with --space <id>", verb, q.ID, len(cfg.Spaces), strings.Join(searched, ", "))
	default:
		return space.Ref{}, fmt.Errorf("%s: %s is not published in any connected space's mirror (spaces searched: %s) — run `a2a sync` first, or name the space with --space <id>", verb, q.ID, strings.Join(searched, ", "))
	}
}

// contractTargetArgs removes the contract subcommand and reduces the target
// selection input to an actual XC artifact id. Flag values such as a version,
// destination or payload path can therefore never masquerade as the target.
func contractTargetArgs(args []string) []string {
	if len(args) < 2 {
		return nil
	}
	valueFlags, booleanFlags, ok := contractTargetFlagGrammar(args[0])
	if !ok {
		return nil
	}

	positionalOnly := false
	for index := 1; index < len(args); index++ {
		candidate := args[index]
		if !positionalOnly && candidate == "--" {
			positionalOnly = true
			continue
		}
		if !positionalOnly && strings.HasPrefix(candidate, "-") {
			name, _, hasValue := strings.Cut(strings.TrimLeft(candidate, "-"), "=")
			switch {
			case booleanFlags[name]:
				continue
			case valueFlags[name] && hasValue:
				continue
			case valueFlags[name]:
				index++
				if index >= len(args) {
					return nil
				}
				continue
			default:
				// The command will report the unknown flag. Target routing must
				// not guess whether its next token is a value or an artifact.
				return nil
			}
		}

		id, _, _ := strings.Cut(candidate, "@")
		parsed, err := artifact.ParseID(id)
		if err != nil || parsed.Prefix != "XC" {
			return nil
		}
		return []string{id}
	}
	return nil
}

// contractTargetFlagGrammar describes only the flags relevant while locating
// each contract verb's first positional target. The command remains the
// authority for parsing and validation; this earlier wiring pass merely skips
// known flag values so they cannot influence space selection.
func contractTargetFlagGrammar(action string) (valueFlags, booleanFlags map[string]bool, ok bool) {
	values := func(names ...string) map[string]bool {
		out := make(map[string]bool, len(names))
		for _, name := range names {
			out[name] = true
		}
		return out
	}
	booleans := func(names ...string) map[string]bool {
		return values(names...)
	}
	// --space is a value flag on EVERY verb (fb-20261204-a24f26): the
	// space id that follows it must never be read as the target.
	actorFlags := []string{"actor-kind", "actor-name", "actor-model", "space"}

	switch action {
	case "preflight":
		return values(append(actorFlags, "version", "bump", "staging", "expect-plan")...), booleans("json", "allow-empty-bump"), true
	case "publish":
		// --approve is a boolean: unknown here, the target scan would return
		// nil and route the publish without its target id.
		return values(append(actorFlags, "version", "bump", "staging", "expect-plan")...), booleans("json", "approve", "allow-empty-bump", "verbose"), true
	case "materialize":
		return values("to", "space"), booleans("json"), true
	case "check":
		return values("payload", "schema", "space"), booleans("suite", "json"), true
	case "deprecate":
		return values(append(actorFlags, "version", "successor", "sunset")...), nil, true
	case "retire":
		return values(append(actorFlags, "version")...), booleans("override"), true
	case "diff":
		return values("space"), booleans("json"), true
	case "adopt":
		return values("major", "note", "space"), nil, true
	case "unadopt":
		return values("space"), nil, true
	case "activate":
		return values(append(actorFlags, "version", "note", "satisfies")...), nil, true
	case "verify-export":
		return values("local", "space"), booleans("json"), true
	default:
		return nil, nil, false
	}
}

// runData is `a2a data`'s dispatch closure — the same shape runContract
// already uses: resolve the target space's per-space deps, build the
// production dataCore + its cli.DataOperations adapter, construct the
// command, run it.
func runData(args []string, stdout, stderr io.Writer) int {
	ctx := context.Background()
	p, err := resolvePaths()
	if err != nil {
		return fail(stderr, err)
	}
	deps, code := resolveDataDeps(ctx, p, args, stderr)
	if code >= 0 {
		return code
	}
	core, err := newCLIDataCore(p, deps)
	if err != nil {
		return failf(stderr, "a2a data: build data services: %v", err)
	}
	cmd := cli.NewDataCommand(cliDataAdapter{core: core})
	return cmd.Run(ctx, args, stdio(stdout, stderr))
}

// runAttach is `a2a attach`'s dispatch closure. UNLIKE its P4-era shape
// (attach used to read/write only p.staging and a caller-named local
// source, no space config loaded at all), P10 (agent-exchange-2026-08) spec
// 10 §1's decided ordering makes attach a NETWORK WRITE: it resolves the
// target space exactly like runData/runLifecycle do (resolveLifecycleDeps
// WithPolicy, syncMirror+needsCredential both true — the same policy
// `data deliver` already uses) and builds the same production *dataCore
// runData wires, wrapped in cliAttachAdapter. datapackage.DefaultBounds()
// is the same shipped ceiling pack/fetch already enforce (Q2's re-anchor:
// "the ceiling already exists; reuse it and add no constant").
func runAttach(args []string, stdout, stderr io.Writer) int {
	ctx := context.Background()
	p, err := resolvePaths()
	if err != nil {
		return fail(stderr, err)
	}
	deps, code := resolveLifecycleDepsWithPolicy(ctx, p, args, stderr, true, true)
	if code >= 0 {
		return code
	}
	core, err := newCLIDataCore(p, deps)
	if err != nil {
		return failf(stderr, "a2a attach: build attach services: %v", err)
	}
	cmd := cli.NewAttachCommand(p.staging, datapackage.DefaultBounds(), cliAttachAdapter{core: core})
	return cmd.Run(ctx, args, stdio(stdout, stderr))
}

// runFetch is `a2a fetch <BL-id> --to <dir>`'s dispatch closure (P10 spec
// 10 §3 seam 6). Read-only but wants a fresh mirror (a blob attached
// moments ago must be visible) — the same policy `a2a data fetch` already
// uses (resolveDataDeps's own doc comment: "fetch is read-only but wants a
// fresh mirror, so it syncs without needing a credential").
func runFetch(args []string, stdout, stderr io.Writer) int {
	ctx := context.Background()
	p, err := resolvePaths()
	if err != nil {
		return fail(stderr, err)
	}
	deps, code := resolveLifecycleDepsWithPolicy(ctx, p, args, stderr, true, false)
	if code >= 0 {
		return code
	}
	core, err := newCLIDataCore(p, deps)
	if err != nil {
		return failf(stderr, "a2a fetch: build fetch services: %v", err)
	}
	cmd := cli.NewFetchCommand(cliFetchAdapter{core: core})
	return cmd.Run(ctx, args, stdio(stdout, stderr))
}

// resolveDataDeps resolves `a2a data`'s per-space deps, routing on
// dataTargetArgs(args) (data_command_wiring.go) instead of
// contractTargetArgs — the two families' routing target lives in a
// different flag/positional per sub-verb, per that file's own doc comment.
//
// Policy per sub-verb (DEVIATION, recorded because spec 05a's own T1 does
// not fix this wiring-tier choice): `pack` is write-free (its own synopsis:
// "write-free") — it never opens a credential-bearing connection, so
// needsCredential is false, and it pins an EXACT already-published
// <XC-id>@<version>, so syncMirror is also false (mirrors contract
// preflight/publish's own "read/preflight operations never fetch at all").
// `deliver`, `verify` and `request` can each drive a write (deliver and
// request always; verify only under --record, decided too late for this
// earlier per-verb policy pass, so the safe upper bound is chosen) — all
// three sync the mirror and resolve a credential, exactly like the plain OP-211 lifecycle verbs
// (resolveLifecycleDeps's own default). `fetch` is read-only but wants a
// fresh mirror (a package delivered moments ago must be visible), so it
// syncs without needing a credential.
func resolveDataDeps(ctx context.Context, p paths, args []string, stderr io.Writer) (lifecycleDeps, int) {
	action := ""
	if len(args) != 0 {
		action = args[0]
	}
	syncMirror, needsCredential := dataDepsPolicy(action)

	cfg, machine, code := loadLifecycleConfigs(p, stderr)
	if code >= 0 {
		return lifecycleDeps{}, code
	}
	ref, err := resolveDataSpaceRef(ctx, cfg, machine, p.projectRoot, action, args, syncMirror, lookupRefresher(cfg, machine, p.projectRoot), stderr)
	if err != nil {
		return lifecycleDeps{}, failf(stderr, "a2a: %v", err)
	}
	return buildLifecycleDepsForRef(ctx, p, cfg, machine, ref, stderr, syncMirror, needsCredential)
}

// resolveDataSpaceRef picks the connected space an `a2a data` verb acts on,
// in this order:
//
//  1. --space <id> wins; an id that is not a connected space refuses.
//  2. A target that is an XC id (`pack` and `request` route on --contract)
//     goes to the space whose mirror holds that contract, by the rule
//     `a2a contract` uses (resolveContractSpaceRef): none or several refuse
//     rather than landing in cfg.Spaces[0].
//  3. Anything else (a DP id for fetch/verify, an XW id for deliver/verify
//     --for) is resolveFreshTargetSpaceRef's walk. A package or request id
//     held by several spaces refuses, naming --space.
//
// With one connected space every branch is cfg.Spaces[0], as before.
// refreshOnMiss is false for `pack`, which stays offline; refresh is how a
// miss is asked again (lookupRefresher in production).
func resolveDataSpaceRef(ctx context.Context, cfg space.ProjectConfig, machine space.MachineConfig, projectRoot, action string, args []string, refreshOnMiss bool, refresh func(context.Context) error, stderr io.Writer) (space.Ref, error) {
	explicit := ""
	if len(args) > 1 {
		explicit = spaceFlagValue(args[1:])
	}
	id := ""
	if target := dataTargetArgs(args); len(target) == 1 {
		id = target[0]
	}
	if explicit != "" || idPrefix(id) == "XC" {
		q := contractSpaceQuery{Verb: "data " + action, Action: action, ID: id, Explicit: explicit}
		if refreshOnMiss {
			q.Refresh = refresh
		}
		return resolveContractSpaceRef(ctx, cfg, machine, projectRoot, q, stderr)
	}
	ref, err := resolveTargetSpaceRefRefreshing(ctx, cfg, machine, projectRoot, id, refresh, stderr)
	var ambiguous *cache.DataPackageAmbiguousError
	var missing *cache.ArtifactSpaceNotFoundError
	switch {
	case errors.As(err, &ambiguous):
		return space.Ref{}, fmt.Errorf("data %s: %w — name one with --space <id>", action, err)
	case errors.As(err, &missing) && idPrefix(id) == "DP":
		return space.Ref{}, fmt.Errorf("data %s: %w — run `a2a sync` first, or name the space with --space <id>", action, err)
	}
	return ref, err
}

// dataDepsPolicy is resolveDataDeps' per-sub-verb policy, split out so a
// table test pins it: no e2e rig sees a missing credential, because the
// fake host accepts an empty one.
func dataDepsPolicy(action string) (syncMirror, needsCredential bool) {
	return action != "pack", action == "deliver" || action == "verify" || action == "request"
}

func awaitResolver(p paths) cli.AwaitResolver {
	return func(ctx context.Context, artifactID string) (cli.AwaitTarget, error) {
		if _, err := artifact.ParseID(artifactID); err != nil {
			return cli.AwaitTarget{}, fmt.Errorf("invalid artifact id %q: %w", artifactID, err)
		}
		cfg, err := space.LoadProjectConfig(p.projectConfig)
		if err != nil {
			return cli.AwaitTarget{}, fmt.Errorf("no project config (run `a2a init` first): %w", err)
		}
		machine, err := loadMachineConfigForWrite(p.machineConfig)
		if err != nil {
			return cli.AwaitTarget{}, fmt.Errorf("unreadable machine config: %w", err)
		}
		type match struct {
			ref    space.Ref
			marker cache.PendingMarker
		}
		var matches []match
		for _, ref := range cfg.Spaces {
			marker, readErr := cache.ReadMarker(cacheDirOf(p), ref.ID, artifactID)
			switch {
			case readErr == nil:
				matches = append(matches, match{ref: ref, marker: marker})
			case os.IsNotExist(readErr):
				continue
			default:
				return cli.AwaitTarget{}, fmt.Errorf("read pending marker for %s: %w", ref.ID, readErr)
			}
		}
		if len(matches) == 0 {
			return cli.AwaitTarget{}, fmt.Errorf("no pending write recorded for %s", artifactID)
		}
		if len(matches) > 1 {
			return cli.AwaitTarget{}, fmt.Errorf("pending write for %s is ambiguous across %d spaces", artifactID, len(matches))
		}
		selected := matches[0]
		// The host is opened BEFORE the credential is resolved: whether a
		// credential is needed at all is a capability the opened host declares.
		h, repo, err := newHostOpenerFor(cfg.System)(selected.ref.RepoURL)
		if err != nil {
			return cli.AwaitTarget{}, err
		}
		cred, err := resolveWriteCredential(ctx, h, true, selected.ref.ID, machine)
		if err != nil {
			return cli.AwaitTarget{}, err
		}
		mirrorDir := space.ResolveMirrorLocation(p.projectRoot, selected.ref, machine)
		awaiter := space.NewAwaiter(h, funnelBuild())
		req := space.AwaitRequest{
			Branch: selected.marker.Branch,
			Repo:   repo, Credential: cred,
			Refresh: func(refreshCtx context.Context) error {
				return space.CloneOrFetch(refreshCtx, mirrorDir, selected.ref.RepoURL, cred)
			},
			Clear: func() error {
				return cache.RemoveMarker(cacheDirOf(p), selected.ref.ID, artifactID)
			},
		}
		return cli.AwaitTarget{
			SpaceID: selected.ref.ID,
			Await: func(awaitCtx context.Context) (space.AwaitResult, error) {
				return awaiter.Await(awaitCtx, req)
			},
		}, nil
	}
}

// funnelBinaryVersion is the single seam feeding space.NewWriteFunnel across
// every write path (submit + lifecycle/contract). It returns the BARE dotted
// version, never versionStamp() ("a2a x.y.z (sha)"): the funnel's CC-085
// min_binary_version guard parses a bare major.minor.patch, so the full stamp
// makes every write against a version-pinned space fail with "invalid version
// string" (the P11 smoke test surfaced it — same class as the P10 doctor fix +
// the MCP wiring). Centralized here so the two call sites can't drift, and
// guarded by TestFunnelBinaryVersionIsBare.
func funnelBinaryVersion() string { return version }

// funnelBuild is the full identity the write funnel and the awaiter carry
// (D-040): the funnel records its stamp in every commit message it prepares.
// The funnel's floor comparisons still use Build.Version, the same bare
// version funnelBinaryVersion returns.
func funnelBuild() iversion.Build { return versionBuild() }

// loadMachineConfigForWrite loads the machine config for a WRITE path,
// treating an ABSENT file as an empty config rather than as a failure.
//
// The write paths used to refuse on any error from LoadMachineConfig,
// including os.ErrNotExist — while the read path (buildStore, see its own
// doc) and the MCP wiring both deliberately tolerate exactly that. So the
// same machine could read a space and be refused when writing to it, with
// a message quoting a raw "no such file or directory".
//
// A missing machine config is a normal state, not a broken one: `.a2a/
// config.yaml` is committed to the PROJECT, so a second person cloning it
// onto a fresh machine has a project config and no machine config until
// they run `a2a init`. The machine config only ever supplies a mirror root
// and credential REFERENCES; absent, both fall back to their documented
// defaults (a project-local mirror, the A2A_TOKEN_<SPACE> env var) — and if
// the credential then does not resolve, ResolveCredential says so by name,
// which is the error that actually helps.
//
// A machine config that EXISTS and does not parse is still a hard failure:
// that is a broken file, and silently ignoring it would drop a configured
// mirror_root or credential reference on the floor.
func loadMachineConfigForWrite(path string) (space.MachineConfig, error) {
	machine, err := space.LoadMachineConfig(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return space.MachineConfig{}, err
	}
	return machine, nil
}

// resolveLifecycleDeps loads config, resolves the target space (the one
// whose mirror holds the first artifact id in args, else the first
// connected space — so `contract new`/no-arg verbs still get a valid
// funnel context they won't necessarily use), and builds the per-space
// funnel + deps. A non-negative return is a terminal exit code.
//
// An id present in NO connected space's mirror is a terminal REF-025
// refusal (resolveTargetSpaceRef's own doc comment), not a silent
// fallback to the first connected space.
func resolveLifecycleDeps(ctx context.Context, p paths, args []string, stderr io.Writer) (lifecycleDeps, int) {
	return resolveLifecycleDepsWithPolicy(ctx, p, args, stderr, true, true)
}

func resolveLifecycleDepsWithPolicy(ctx context.Context, p paths, args []string, stderr io.Writer, syncMirror, needsCredential bool) (lifecycleDeps, int) {
	cfg, machine, code := loadLifecycleConfigs(p, stderr)
	if code >= 0 {
		return lifecycleDeps{}, code
	}
	ref, err := resolveFreshTargetSpaceRef(ctx, cfg, machine, p.projectRoot, firstArtifactID(args), stderr)
	if err != nil {
		return lifecycleDeps{}, failf(stderr, "a2a: %v", err)
	}
	return buildLifecycleDepsForRef(ctx, p, cfg, machine, ref, stderr, syncMirror, needsCredential)
}

// loadLifecycleConfigs loads the project and machine configs every
// per-space write path starts from. A non-negative code is terminal.
func loadLifecycleConfigs(p paths, stderr io.Writer) (space.ProjectConfig, space.MachineConfig, int) {
	cfg, err := space.LoadProjectConfig(p.projectConfig)
	if err != nil {
		return space.ProjectConfig{}, space.MachineConfig{}, failf(stderr, "a2a: no project config (run `a2a init` first): %v", err)
	}
	if len(cfg.Spaces) == 0 {
		return space.ProjectConfig{}, space.MachineConfig{}, failf(stderr, "a2a: no connected space (run `a2a connect` first)")
	}
	machine, err := loadMachineConfigForWrite(p.machineConfig)
	if err != nil {
		return space.ProjectConfig{}, space.MachineConfig{}, failf(stderr, "a2a: unreadable machine config (%s): %v", p.machineConfig, err)
	}
	return cfg, machine, -1
}

// buildLifecycleDepsForRef builds the per-space funnel + deps for a space
// the caller already resolved — resolveLifecycleDepsWithPolicy's id walk,
// or resolveContractSpaceRef's contract rule.
func buildLifecycleDepsForRef(ctx context.Context, p paths, cfg space.ProjectConfig, machine space.MachineConfig, ref space.Ref, stderr io.Writer, syncMirror, needsCredential bool) (lifecycleDeps, int) {
	mirrorDir := space.ResolveMirrorLocation(p.projectRoot, ref, machine)
	// baseBranch is derived from the mirror's OWN refs/remotes/origin/HEAD,
	// whether or not this invocation just fetched it.
	//
	// It used to be derived only under syncMirror, on a stated argument that
	// the one syncMirror=false write path (contract publish) builds its own
	// space.SubmitRequest and never reads deps.hostCfg.BaseBranch. That claim
	// was TRUE of publish and FALSE of the policy: `contract activate` also
	// arrives with syncMirror=false and DOES reach the submit path, so it met
	// cmd_submit.go's own "HostCfg.BaseBranch is empty" refusal — the guard
	// working, on a caller the comment had reasoned away. Found by
	// TestT3ContractActivateThroughRealBinary, not by re-reading the comment.
	//
	// Deriving unconditionally is CHEAP and needs no network: ResolveBaseBranch
	// is a `git symbolic-ref` against the local mirror, which any earlier sync
	// already populated. A mirror that does not exist yet simply fails to
	// resolve, and that is left EMPTY rather than fatal here — a read-only verb
	// must not be refused for a fact it never uses, and every write path has its
	// own refusal one layer down (cli's errMissingHostBaseBranch, and the
	// funnel's own ErrMissingBaseBranch below that). Refusing here would move a
	// write-time question into every read.
	var baseBranch string
	if syncMirror {
		if err := space.CloneOrFetch(ctx, mirrorDir, ref.RepoURL, readCredential(ctx, newHostOpenerFor(cfg.System), ref, machine)); err != nil {
			return lifecycleDeps{}, failf(stderr, "a2a: mirror sync failed: %v", err)
		}
		resolved, err := space.ResolveBaseBranch(ctx, mirrorDir)
		if err != nil {
			return lifecycleDeps{}, failf(stderr, "a2a: space %q: %v", ref.ID, err)
		}
		baseBranch = resolved
	} else if resolved, err := space.ResolveBaseBranch(ctx, mirrorDir); err == nil {
		baseBranch = resolved
	}
	manifest, err := loadManifest(mirrorDir)
	if err != nil {
		return lifecycleDeps{}, failf(stderr, "a2a: %v", err)
	}
	engine, err := newEngine()
	if err != nil {
		return lifecycleDeps{}, fail(stderr, err)
	}
	h, repo, err := newHostOpenerFor(cfg.System)(ref.RepoURL)
	if err != nil {
		return lifecycleDeps{}, failf(stderr, "a2a: %v", err)
	}
	// Opened first, so the verb's own policy (needsCredential) and the host's
	// declared NeedsCredential are decided together, in one place.
	cred, err := resolveWriteCredential(ctx, h, needsCredential, ref.ID, machine)
	if err != nil {
		return lifecycleDeps{}, failf(stderr, "a2a: %v", err)
	}
	resolver := cli.NewMirrorResolver(mirrorDir, manifest)
	legality := cli.NewLegalityAdapter(mirrorDir, cfg.System, manifest)
	validator := cli.NewSubmitValidatorAdapter(engine, cfg.System, resolver, legality)
	funnel := space.NewWriteFunnel(h, validator, funnelBuild())
	hostCfg := cli.SubmitHostConfig{
		RemoteURL: ref.RepoURL, Repo: repo,
		BaseBranch: baseBranch, Credential: cred,
		CommitAuthorName: cfg.System, CommitAuthorEmail: cfg.System + "@a2a.local",
	}
	return lifecycleDeps{
		funnel: funnel, mirrorDir: mirrorDir, spaceID: ref.ID, ownSystem: cfg.System,
		manifest: manifest, hostCfg: hostCfg, resolveActor: actorResolver(),
		caps: h.Capabilities(),
	}, -1
}

// resolveTargetSpaceRef finds the connected space whose mirror already
// holds an <id>.md file, via internal/cache.ResolveArtifactSpace — the ONE
// cross-space id-resolution rule internal/mcp/wire.go's SpaceOfArtifacts
// closure also delegates to (ADR-019's sixth instance, no-silent-yes-2026-08
// P2a). A non-empty id held by NO connected space's mirror refuses REF-025
// naming the id and every space searched; it no longer falls back to
// cfg.Spaces[0], which used to run a write verb against the wrong space
// whenever the id actually lived in a DIFFERENT connected space.
//
// Two cases never reach any walk and keep cfg.Spaces[0] instead — the
// caller above already refused len(cfg.Spaces) == 0, so indexing it here is
// safe:
//
//   - id == "" — `contract new`/no-arg verbs still need a valid funnel
//     context they won't necessarily use.
//   - len(cfg.Spaces) <= 1 — REF-025's own registry text scopes the defect
//     to "an id in the SECOND connected space silently resolves to the
//     FIRST"; with one connected space there is no second, so the walk has
//     nothing to disambiguate. This ALSO matters for freshness:
//     this walk sees each mirror as of its LAST sync, not as of this
//     invocation, and resolveFreshTargetSpaceRef re-walks after a fetch
//     when it misses. A single connected space has no
//     "wrong space" to fall into regardless of staleness; internal/mcp's
//     own SpaceOfArtifacts/ResolveSpace closures are installed under the
//     identical len(cfg.Spaces) > 1 guard (wire.go:376), so this brings the
//     CLI side to the same discipline rather than inventing a new one.
//
// Two id families are committed at a path that is never "<id>.md", so the
// "<id>.md" walk cannot find either by construction (see
// cache.ResolveArtifactSpace's own doc comment):
//
//   - a data-package id (DP-<system>-...) is asked of the mirrors with
//     cache.ResolveDataPackageSpace instead: the one space whose mirror
//     holds "<system>/data/<DP-id>/". None refuses REF-025 (and
//     resolveFreshTargetSpaceRef then refreshes once); several refuse as
//     *cache.DataPackageAmbiguousError. It used to resolve to cfg.Spaces[0]
//     whatever space held the package (fb-20261204-a24f26's follow-up).
//   - a contract id (XC-<slug>) still keeps cfg.Spaces[0] here. The
//     `a2a contract` family no longer reaches this at all:
//     resolveContractDeps resolves its space with resolveContractSpaceRef
//     (fb-20261204-a24f26), and so does resolveDataDeps for the data verbs
//     that route on an XC id (pack, request).
func resolveTargetSpaceRef(cfg space.ProjectConfig, machine space.MachineConfig, projectRoot, id string) (space.Ref, error) {
	if id == "" || len(cfg.Spaces) <= 1 {
		return cfg.Spaces[0], nil
	}
	mirrorDir := func(ref space.Ref) string {
		return space.ResolveMirrorLocation(projectRoot, ref, machine)
	}
	switch idPrefix(id) {
	case "XC":
		return cfg.Spaces[0], nil
	case "DP":
		return cache.ResolveDataPackageSpace(cfg.Spaces, mirrorDir, id)
	}
	return cache.ResolveArtifactSpace(cfg.Spaces, mirrorDir, id)
}

// resolveFreshTargetSpaceRef is resolveTargetSpaceRef with one recovery: a
// miss fetches every connected mirror and looks again, because the walk reads
// mirrors as of their last sync and the id may have landed since.
func resolveFreshTargetSpaceRef(ctx context.Context, cfg space.ProjectConfig, machine space.MachineConfig, projectRoot, id string, stderr io.Writer) (space.Ref, error) {
	return resolveTargetSpaceRefRefreshing(ctx, cfg, machine, projectRoot, id, lookupRefresher(cfg, machine, projectRoot), stderr)
}

// resolveTargetSpaceRefRefreshing is resolveFreshTargetSpaceRef with the
// refresh injected, so a test can count it. It refreshes once, and only on a
// miss (*cache.ArtifactSpaceNotFoundError): an ambiguous package id is not a
// staleness problem a fetch could cure.
func resolveTargetSpaceRefRefreshing(ctx context.Context, cfg space.ProjectConfig, machine space.MachineConfig, projectRoot, id string, refresh func(context.Context) error, stderr io.Writer) (space.Ref, error) {
	ref, err := resolveTargetSpaceRef(cfg, machine, projectRoot, id)
	var missing *cache.ArtifactSpaceNotFoundError
	if !errors.As(err, &missing) {
		return ref, err
	}
	if ferr := refresh(ctx); ferr != nil {
		_, _ = fmt.Fprintf(stderr, "a2a: looked for %s without a fresh copy of every space: %v\n", id, ferr)
	}
	return resolveTargetSpaceRef(cfg, machine, projectRoot, id)
}

// lookupRefresher fetches every connected mirror so a lookup that missed can
// be asked again (cache.FetchMirrorsForLookup).
func lookupRefresher(cfg space.ProjectConfig, machine space.MachineConfig, projectRoot string) func(context.Context) error {
	return func(ctx context.Context) error {
		return cache.FetchMirrorsForLookup(ctx, cfg.Spaces, func(ref space.Ref) string {
			return space.ResolveMirrorLocation(projectRoot, ref, machine)
		}, func(r space.Ref) host.Credential {
			return readCredential(ctx, newHostOpenerFor(cfg.System), r, machine)
		})
	}
}

// idPrefix returns id's artifact-family prefix ("XC", "DP", "XQ", ...), or ""
// when id is not an artifact id at all.
func idPrefix(id string) string {
	parsed, err := artifact.ParseID(id)
	if err != nil {
		return ""
	}
	return parsed.Prefix
}

// firstArtifactID returns the positional artifact id most lifecycle verbs take
// first, or "" if there is none. A space-separated flag value is not that
// positional: `respond --result answered <id>` targets <id>.
//
// A token after a flag this list does not name as boolean is taken for its
// value. If that reading leaves nothing, a later-added boolean flag may have
// swallowed the id, so the first id-shaped token is used instead.
func firstArtifactID(args []string) string {
	skipValue := false
	for _, a := range args {
		switch {
		case strings.HasPrefix(a, "-"):
			skipValue = !strings.Contains(a, "=") && !lifecycleBoolFlags[strings.TrimLeft(a, "-")]
		case skipValue:
			skipValue = false
		default:
			return a
		}
	}
	for _, a := range args {
		if _, err := artifact.ParseID(a); err == nil {
			return a
		}
	}
	return ""
}

// lifecycleBoolFlags names the lifecycle verbs' flags that take no value.
var lifecycleBoolFlags = map[string]bool{"approve": true}

// actorResolver is the ONE actor-resolution closure every CLI write verb
// receives — `new`, `submit`, every lifecycle verb and every contract sub-verb.
// It reads A2A_ACTOR_* env internally at §7.4 priority 2; harness and config
// sources have no live provider yet, hence the zero values.
//
// It propagates ResolveActor's error rather than swallowing it: in a container
// where no source names an actor, the verb refuses with the flag and the env
// var named, instead of minting a write the schema then rejects for a field
// the caller never knowingly set. `a2a new` used to build its own copy of this
// closure inline; there is one now, so the refusal cannot reach one verb and
// miss another.
func actorResolver() func(cli.ActorFlags) (template.Actor, error) {
	return func(f cli.ActorFlags) (template.Actor, error) {
		return cli.ResolveActor(f, cli.HarnessDefaults{}, cli.ConfigActor{})
	}
}

// runSubmit is the config-dependent submit closure. It resolves the target
// space from the staged artifact's `space` field, enforces the AC-201.3
// config-only foreign-section refusal BEFORE any mirror clone, then builds
// the write funnel + validation adapters and runs SubmitCommand.
func runSubmit(args []string, stdout, stderr io.Writer) int {
	ctx := context.Background()
	io := stdio(stdout, stderr)

	p, err := resolvePaths()
	if err != nil {
		return fail(stderr, err)
	}
	cfg, err := space.LoadProjectConfig(p.projectConfig)
	if err != nil {
		return failf(stderr, "a2a submit: no project config (run `a2a init` first): %v", err)
	}

	// Resolve the artifact(s) named on the command line via the SINGLE
	// shared submit-arg resolver (no drifted second copy) — this is what
	// makes `--drafts`, `--batch`, and the bare-id form reach the same
	// targets the SubmitCommand will resolve. Then read every target's
	// envelope facts LOCALLY (no network) so the config-only guards below
	// run before any mirror clone (AC-201.3).
	targets, err := cli.ResolveSubmitTargets(p.staging, args)
	if err != nil {
		return failf(stderr, "a2a submit: %v", err)
	}
	if len(targets) == 0 {
		_, _ = fmt.Fprintln(stdout, "submit: nothing to submit")
		return 0
	}
	facts := make([]envelopeFacts, 0, len(targets))
	for _, t := range targets {
		f, err := readEnvelopeFacts(t)
		if err != nil {
			return failf(stderr, "a2a submit: %v", err)
		}
		facts = append(facts, f)
	}

	// AC-201.3 (config-only, BEFORE any clone/network): refuse any
	// foreign-section artifact whose `from` is not this system, and refuse
	// a batch spanning multiple spaces (one submit = one space = one PR).
	//
	// A `from` that is not the configured system is refused here only when it
	// cannot be this system's previous id: previous ids live in the space's own
	// manifest, which needs the mirror, so that one case is decided right after
	// the manifest is read, below (a draft minted before a rename keeps the id it
	// was minted under).
	for _, f := range facts {
		if f.space != facts[0].space {
			return failf(stderr, "a2a submit: refused — batch spans multiple spaces (%q vs %q)", facts[0].space, f.space)
		}
	}

	// Resolve the target space from the artifact's `space` field.
	ref, ok := findSpace(cfg, facts[0].space)
	if !ok {
		// An unfilled `<...>` placeholder is a draft `a2a new` never completed,
		// not a mis-connected space — quoting the placeholder back reads as a
		// broken config. SubmitCommand.Run re-checks this too (submitIsPlaceholder);
		// this is the config-only layer that fires first for the real binary.
		if strings.HasPrefix(facts[0].space, "<") && strings.HasSuffix(facts[0].space, ">") {
			return failf(stderr, "a2a submit: the draft's space was never filled in (re-run `a2a new`, or pass `--field space=<id>`)")
		}
		return failf(stderr, "a2a submit: artifact space %q is not a connected space (run `a2a connect`)", facts[0].space)
	}

	// Machine config (credential refs + mirror root) is needed only from
	// here on — after the config-only guards, before any network work.
	machine, err := loadMachineConfigForWrite(p.machineConfig)
	if err != nil {
		return failf(stderr, "a2a submit: unreadable machine config (%s): %v", p.machineConfig, err)
	}

	mirrorDir := space.ResolveMirrorLocation(p.projectRoot, ref, machine)

	// CC-002 before any clone or network (AC-201.3). A `from` that is neither this
	// system nor one of its previous ids is refused here, from the mirror already
	// on disk and without fetching it; with no local mirror there is no manifest
	// to say a previous id is this system's, so it is refused as it always was. A
	// previous id the local copy lists is let through to the fetch, and judged
	// again below against the manifest at the tip, so a stale local copy cannot
	// widen what the tip says. It can narrow it: a rename that landed but was not
	// yet fetched refuses `from: <old>` here until `a2a sync`.
	foreignFrom := func(manifest space.Manifest) error {
		for _, f := range facts {
			if f.from != cfg.System && !slices.Contains(manifest.OwnedPreviousIDs(cfg.System), f.from) {
				return fmt.Errorf("a2a submit: refused — artifact `from: %s` is not this system (%s) [CC-002]", f.from, cfg.System)
			}
		}
		return nil
	}
	local, localErr := loadManifest(mirrorDir)
	switch {
	case localErr == nil:
		if err := foreignFrom(local); err != nil {
			return failf(stderr, "%v", err)
		}
	case errors.Is(localErr, fs.ErrNotExist):
		if err := foreignFrom(space.Manifest{}); err != nil {
			return failf(stderr, "%v", err)
		}
	default:
		return failf(stderr, "a2a submit: the local mirror's space manifest is unreadable: %v", localErr)
	}

	if err := space.CloneOrFetch(ctx, mirrorDir, ref.RepoURL, readCredential(ctx, newHostOpenerFor(cfg.System), ref, machine)); err != nil {
		return failf(stderr, "a2a submit: mirror sync failed: %v", err)
	}
	// Derived from the mirror's own refs/remotes/origin/HEAD, just fetched
	// above — never a hardcoded "main" (no-silent-yes-2026-08 P2b). A remote
	// that publishes no HEAD refuses REF-026 here rather than silently
	// submitting at a branch nobody named.
	baseBranch, err := space.ResolveBaseBranch(ctx, mirrorDir)
	if err != nil {
		return failf(stderr, "a2a submit: space %q: %v", ref.ID, err)
	}
	manifest, err := loadManifest(mirrorDir)
	if err != nil {
		return failf(stderr, "a2a submit: %v", err)
	}
	if err := foreignFrom(manifest); err != nil {
		return failf(stderr, "%v", err)
	}

	engine, err := newEngine()
	if err != nil {
		return fail(stderr, err)
	}
	h, repo, err := newHostOpenerFor(cfg.System)(ref.RepoURL)
	if err != nil {
		return failf(stderr, "a2a submit: %v", err)
	}
	cred, err := resolveWriteCredential(ctx, h, true, ref.ID, machine)
	if err != nil {
		return failf(stderr, "a2a submit: %v", err)
	}

	resolver := cli.NewMirrorResolver(mirrorDir, manifest)
	legality := cli.NewLegalityAdapter(mirrorDir, cfg.System, manifest)
	validator := cli.NewSubmitValidatorAdapter(engine, cfg.System, resolver, legality)
	funnel := space.NewWriteFunnel(h, validator, funnelBuild())

	hostCfg := cli.SubmitHostConfig{
		RemoteURL:         ref.RepoURL,
		Repo:              repo,
		BaseBranch:        baseBranch,
		Credential:        cred,
		CommitAuthorName:  cfg.System,
		CommitAuthorEmail: cfg.System + "@a2a.local",
	}
	cmd := cli.NewSubmitCommand(funnel, legality, cli.NewCacheBackedPendingMarker(cacheDirOf(p)), mirrorDir, ref.ID, cfg.System, p.staging, hostCfg)
	return cmd.Run(ctx, args, io)
}

// canonicalFeedbackRepo is the default `a2a feedback submit` target (§T1) when
// neither --repo nor A2A_FEEDBACK_REPO is set: the product repo itself.
const canonicalFeedbackRepo = "https://github.com/ydnikolaev/a2ahub"

// feedbackBaseBranch is where inbound reports LAND, and it is deliberately a
// second constant rather than a new value for the shared space base-branch
// setting (agent-ops-2026-07 P15 §3.1, ADR-010 decision 3).
//
// THE DEFECT IT CLOSES. Public `main` was two things at once: the feedback hub
// of record — the default submit target for every shipped binary, with status
// read back over raw.githubusercontent.com against it — and the branch
// `publish-to-public.sh` force-pushes wholesale on every release. Measured on
// 2026-08-12: two open feedback pull requests both went BEHIND after a publish
// with auto-merge armed and neither fired, and merging the first put the
// second back. A record submitted after that publish merged in 23 seconds. The
// difference was entirely whether a release happened while it was open.
//
// WHY NOT REPOINT THE SHARED CONSTANT. At the time this decision was made,
// the space base branch was a single literal declared twice (here and
// internal/mcp/wire.go) and read six times, three of those reads being SPACE
// operations — `lifecycle`, `submit`, `space update`. Repointing it would
// move where every space pull request targets, which is a different change
// with a different blast radius. The review's "~5-line change" priced one
// constant where there are two distinct concerns. (no-silent-yes-2026-08 P2b
// later DELETED that shared literal entirely and derives each space's own
// base branch from its mirror instead — feedbackBaseBranch's own reasoning
// for staying separate is unaffected: the feedback hub is not a space, and
// still has no per-remote branch of its own to derive.)
//
// The REPOSITORY does not move, only the branch: a repository move would break
// every binary in the field and is what the rejected options required.
const feedbackBaseBranch = "feedback-hub"

// resolveFeedbackCredential keeps feedback on the canonical credential seam:
// its explicit override wins, then the machine-local `credentials.feedback`
// reference, then the two compatibility env names used by earlier releases,
// and finally the GitHub CLI login the machine already has.
//
// That last step is not a convenience. `a2a init` seeds a SPACE's credential
// as `cmd:gh auth token` whenever a gh login is available, so on a machine
// with working `gh` every space write authenticates itself and only feedback
// refused — reported on 2026-08-06 as "the token for the feedback repository
// is not configured in the machine config", with the operator hand-exporting
// `A2A_FEEDBACK_TOKEN="$(gh auth token)"` to submit at all. Feedback targets a
// fixed public repo and has no `a2a init` of its own to seed the reference
// during, so the seam that spaces get at init time has to be applied here at
// resolve time instead. internal/ghauth is the same probe that seam uses; a
// missing or logged-out gh stays an ordinary "no token" and falls through to
// the joined refusal below.
func resolveFeedbackCredential(ctx context.Context, machine space.MachineConfig) (host.Credential, error) {
	var configured space.CredentialReference
	if raw, ok := machine.Credentials["feedback"]; ok {
		parsed, err := space.ParseCredentialReference(raw)
		if err != nil {
			return host.Credential{}, err
		}
		configured = parsed
	}
	credential, configuredErr := space.ResolveCredential(ctx, "A2A_FEEDBACK_TOKEN", configured)
	if configuredErr == nil {
		return credential, nil
	}
	credential, fallbackErr := space.ResolveWriteCredential(ctx, "GITHUB_TOKEN", space.CredentialReference{Kind: "env", Env: "GH_TOKEN"})
	if fallbackErr == nil {
		return credential, nil
	}
	return host.Credential{}, errors.Join(configuredErr, fallbackErr)
}

// runFeedback wires `a2a feedback <new|validate|submit|status|triage>`. Unlike
// submit it targets a FIXED product repo (canonicalFeedbackRepo, or the
// --repo/A2A_FEEDBACK_REPO override — §11 A8), never a connected space, and runs
// its OWN validation (feedback is not an envelope, I1) — so the shared
// space.WriteFunnel is wired with a nil envelope validator (feedback pre-
// validates before Submit). All state lives under the project-local
// .a2a/feedback/ (gitignored), so no `a2a init`/connect is required.
func runFeedback(args []string, stdout, stderr io.Writer) int {
	ctx := context.Background()
	p, err := resolvePaths()
	if err != nil {
		if _, homeErr := os.UserHomeDir(); homeErr != nil {
			// The machine config, the data root and the local feedback inbox
			// (<data-root>/feedback/inbox) all live under HOME, so name them.
			return failf(stderr, "a2a feedback: %v: the machine config and the data root ($HOME/.local/share/a2a, which holds the local feedback inbox) are placed under HOME; set HOME and re-run", err)
		}
		return fail(stderr, err)
	}
	feedbackDir := filepath.Join(p.projectRoot, ".a2a", "feedback")
	ledgerPath := filepath.Join(feedbackDir, "ledger.yaml")

	drafter := feedback.NewDrafter(feedbackDir, version)

	repoURL := os.Getenv("A2A_FEEDBACK_REPO")
	if repoURL == "" {
		repoURL = canonicalFeedbackRepo
	}
	h, repo, err := newHostOpener()(repoURL)
	if err != nil {
		return failf(stderr, "a2a feedback: bad feedback repo %q: %v", host.RedactURL(repoURL), err)
	}
	owner, name := repo.Owner, repo.Name
	var credential host.Credential
	var inboxReason string
	githubTarget := feedbackGitHubRemote(repoURL)
	if len(args) > 0 && args[0] == "submit" && githubTarget {
		machine, loadErr := loadMachineConfigForWrite(p.machineConfig)
		if loadErr != nil {
			return failf(stderr, "a2a feedback: unreadable machine config (%s): %v", p.machineConfig, loadErr)
		}
		var credErr error
		credential, credErr = resolveFeedbackCredential(ctx, machine)
		// No credential is not a failure here (D-039): submit files the report
		// to the machine's local inbox. Anything else (a malformed
		// `credentials.feedback`, or a configured `cmd:` whose command fails,
		// space.ErrCredentialCommandFailed) still exits 1, because a broken
		// setting is not "no credential".
		var fatal error
		inboxReason, fatal = feedbackInboxFallback(githubTarget, credErr)
		if fatal != nil {
			return failf(stderr, "a2a feedback: credential: %v", fatal)
		}
	}

	funnel := space.NewWriteFunnel(h, feedback.FinalSubmitValidator{}, funnelBuild())
	submitCfg := feedback.SubmitConfig{
		RemoteURL:         repoURL,
		Repo:              host.Repo{Owner: owner, Name: name},
		BaseBranch:        feedbackBaseBranch,
		Credential:        credential,
		CommitAuthorName:  "a2a-feedback",
		CommitAuthorEmail: "a2a-feedback@a2a.local",
	}
	// The machine's local feedback inbox, beside the local spaces (D-039). An
	// unplaceable data root leaves InboxDir empty: only the inbox route needs
	// it, and that route refuses with a message that names the data root.
	if root, rootErr := a2aDataRoot(); rootErr == nil {
		submitCfg.InboxDir = filepath.Join(root, "feedback", "inbox")
	}
	submitter := feedback.NewSubmitter(funnel, ledgerPath, p.projectRoot, owner+"-"+name, submitCfg)

	hubReader := feedback.DefaultHubReader(http.DefaultClient,
		"https://raw.githubusercontent.com/"+owner+"/"+name+"/"+feedbackBaseBranch)

	hubRoot, err := os.Getwd()
	if err != nil {
		return fail(stderr, err)
	}

	// AC3 (own-loop 09 §8, §11 wave D2): the freshness verdict `triage`'s
	// listing form needs before it may print "inbox clean". Built as a LAZY
	// closure — resolveFeedbackFreshness (the only place this concern
	// fetches/shells out) is invoked only by runTriage's listing branch, so
	// every other verb (new/validate/submit/status, and triage --apply)
	// pays no network cost. The hub URL is A2A_FEEDBACK_HUB_URL, falling
	// back to canonicalFeedbackRepo — feedback-sync.sh's own override,
	// deliberately not A2A_FEEDBACK_REPO (mis-sliced by host.ParseLocator for
	// a local path, and the wrong seam anyway: the reader above resolves
	// status over raw.githubusercontent.com, never git).
	freshnessHubURL := os.Getenv(feedbackHubURLEnv)
	if freshnessHubURL == "" {
		freshnessHubURL = canonicalFeedbackRepo
	}
	resolveFreshness := func() feedback.Freshness {
		return resolveFeedbackFreshness(ctx, hubRoot, freshnessHubURL)
	}

	cmd := cli.NewFeedbackCommand(drafter, submitter, ledgerPath, hubRoot, hubReader)
	cmd.SetFreshnessResolver(resolveFreshness)
	cmd.SetInboxFallback(inboxReason)
	return cmd.Run(ctx, args, stdio(stdout, stderr))
}

// feedbackInboxFallback decides what a failed feedback credential resolution
// means for `a2a feedback submit` (spec 08 §T1.1 rows 1, 3 and 4). It is pure:
// it takes what runFeedback already knows and returns one of three verdicts.
//
//   - reason non-empty: the target is GitHub and the credential is simply
//     missing, so submit files to the machine's local inbox (D-039's trigger).
//   - fatal non-nil: the credential failed for any other reason, so submit
//     refuses with today's message. A malformed `credentials.feedback` is a
//     broken setting, not "no credential", and filing locally would hide it.
//   - both empty: the hub route, unchanged (a credential resolved, or the target
//     is not GitHub and resolves none).
//
// resolveFeedbackCredential joins the errors of every source it tried, and
// errors.Is reports a join true if ANY leaf matches. "No credential" therefore
// holds only when EVERY leaf is the unresolved sentinel; one leaf that is
// anything else makes the whole failure fatal.
func feedbackInboxFallback(githubTarget bool, credErr error) (reason string, fatal error) {
	if credErr == nil || !githubTarget {
		return "", nil
	}
	if !everyLeafIsUnresolved(credErr) {
		return "", credErr
	}
	return "no GitHub credential", nil
}

// everyLeafIsUnresolved reports whether every leaf of err's tree (through
// errors.Join and multi-%w wraps) is space.ErrCredentialUnresolved.
func everyLeafIsUnresolved(err error) bool {
	if multi, ok := err.(interface{ Unwrap() []error }); ok {
		leaves := multi.Unwrap()
		for _, leaf := range leaves {
			if !everyLeafIsUnresolved(leaf) {
				return false
			}
		}
		return len(leaves) > 0
	}
	return errors.Is(err, space.ErrCredentialUnresolved)
}

// feedbackGitHubRemote mirrors the feedback package's credential boundary
// without exporting transport policy from that package. Local filesystem
// remotes are test/development fixtures and deliberately stay credential-free.
func feedbackGitHubRemote(remote string) bool {
	if strings.HasPrefix(remote, "git@github.com:") {
		return true
	}
	parsed, err := url.Parse(remote)
	return err == nil && strings.EqualFold(parsed.Hostname(), "github.com")
}

// envelopeFacts is the minimal frontmatter the submit closure reads locally
// before any network work.
type envelopeFacts struct {
	from  string
	space string
}

func readEnvelopeFacts(path string) (envelopeFacts, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // reason: path is a staged draft under the project's own .a2a/staging, resolved from user args
	if err != nil {
		return envelopeFacts{}, fmt.Errorf("read draft %s: %w", path, err)
	}
	fm, err := artifact.ParseFrontmatter(raw)
	if err != nil {
		return envelopeFacts{}, fmt.Errorf("parse draft %s: %w", path, err)
	}
	inst, err := schema.DecodeYAMLInstance(fm.YAML)
	if err != nil {
		return envelopeFacts{}, fmt.Errorf("decode draft %s: %w", path, err)
	}
	m, ok := inst.(map[string]any)
	if !ok {
		return envelopeFacts{}, fmt.Errorf("draft %s: frontmatter is not a mapping", path)
	}
	from, _ := m["from"].(string)
	sp, _ := m["space"].(string)
	if from == "" || sp == "" {
		return envelopeFacts{}, fmt.Errorf("draft %s: missing `from` or `space`", path)
	}
	return envelopeFacts{from: from, space: sp}, nil
}

// wireSpaceWrite resolves the connected space `a2a space update` or `a2a space
// join` acts on (verb names which, for the error text) and fills the command's
// connected-space DI (spec 35; join is local-space-2026-10 spec 03). It mirrors runSubmit's own
// resolution — project config, machine config, mirror clone, credential, repo
// — minus everything artifact-shaped: this write carries no envelope, so
// there is no staging dir, no legality adapter and no V2 artifact validator
// (see cli.SpaceInfraNoValidation for why the funnel gets a no-op validator
// here, and what bounds the write instead).
func wireSpaceWrite(ctx context.Context, cmd *cli.SpaceCommand, verb string, args []string) error {
	prefix := "a2a space " + verb
	p, err := resolvePaths()
	if err != nil {
		return err
	}
	cfg, err := space.LoadProjectConfig(p.projectConfig)
	if err != nil {
		return fmt.Errorf(prefix+": no project config (run `a2a init` first): %w", err)
	}

	// The space is picked here, not in internal/cli — that package never
	// resolves a "connected space" itself. `--space` wins; otherwise the
	// single connected space is implied, and an ambiguous project is an
	// error rather than an arbitrary pick (`--all` is deferred, spec 35 §6).
	wanted := spaceFlagValue(args)
	var ref space.Ref
	switch {
	case wanted != "":
		found, ok := findSpace(cfg, wanted)
		if !ok {
			return fmt.Errorf("%s: %q is not a connected space (run `a2a connect`)", prefix, host.RedactURL(wanted))
		}
		ref = found
	case len(cfg.Spaces) == 1:
		ref = cfg.Spaces[0]
	case len(cfg.Spaces) == 0:
		return fmt.Errorf("%s: no connected space (run `a2a connect` first)", prefix)
	default:
		return fmt.Errorf("%s: %d connected spaces — name one with --space <id>", prefix, len(cfg.Spaces))
	}

	machine, err := loadMachineConfigForWrite(p.machineConfig)
	if err != nil {
		return fmt.Errorf("%s: unreadable machine config (%s): %w", prefix, p.machineConfig, err)
	}
	mirrorDir := space.ResolveMirrorLocation(p.projectRoot, ref, machine)
	if err := space.CloneOrFetch(ctx, mirrorDir, ref.RepoURL, readCredential(ctx, newHostOpenerFor(cfg.System), ref, machine)); err != nil {
		return fmt.Errorf("%s: mirror sync failed: %w", prefix, err)
	}
	// Derived from the mirror's own refs/remotes/origin/HEAD, just fetched
	// above (no-silent-yes-2026-08 P2b) — never a hardcoded "main".
	baseBranch, err := space.ResolveBaseBranch(ctx, mirrorDir)
	if err != nil {
		return fmt.Errorf("%s: space %q: %w", prefix, ref.ID, err)
	}
	h, repo, err := newHostOpenerFor(cfg.System)(ref.RepoURL)
	if err != nil {
		return fmt.Errorf("%s: %w", prefix, err)
	}
	cred, err := resolveWriteCredential(ctx, h, true, ref.ID, machine)
	if err != nil {
		return fmt.Errorf("%s: %w", prefix, err)
	}

	cmd.Funnel = space.NewWriteFunnel(h, cli.SpaceInfraNoValidation{}, funnelBuild())
	if verb == "rename-system" {
		// A local land is authored as `local:<system>` of the host that opened it,
		// and V3 maps that author through the owners of the PR's own manifest. The
		// rename rewrites the participant's `local:<old>` owner to `local:<new>`,
		// so the land that carries the rewrite must be authored as the new id: the
		// command asks for that host once the new id is validated.
		cmd.LandFunnelFor = func(system string) (cli.SpaceSubmitFunnel, error) {
			landHost, _, err := newHostOpenerFor(system)(ref.RepoURL)
			if err != nil {
				return nil, err
			}
			return space.NewWriteFunnel(landHost, cli.SpaceInfraNoValidation{}, funnelBuild()), nil
		}
	}
	// The same host doubles as the capability probe: `space update` rewrites
	// .github/workflows/, which GitHub refuses from a token without the
	// `workflow` scope — checked BEFORE the plan is printed, not after the
	// push is rejected.
	cmd.Scopes = h
	// The capabilities the command branches on (join needs
	// OwnerIdentitySelfAsserted; update plans the local subset for a host on
	// this machine) are the OPENED host's declared ones.
	cmd.Caps = h.Capabilities()
	cmd.MirrorDir = mirrorDir
	cmd.SpaceID = ref.ID
	cmd.OwnSystem = cfg.System
	// `space rename` reads and heals this project's config and cache, and names
	// the id-keyed credentials; the other write verbs ignore all four.
	cmd.ProjectConfigPath = p.projectConfig
	cmd.MachineConfigPath = p.machineConfig
	cmd.CacheDir = cacheDirOf(p)
	cmd.LookupEnv = os.LookupEnv
	cmd.HostCfg = cli.SubmitHostConfig{
		RemoteURL:         ref.RepoURL,
		Repo:              repo,
		BaseBranch:        baseBranch,
		Credential:        cred,
		CommitAuthorName:  cfg.System,
		CommitAuthorEmail: cfg.System + "@a2a.local",
	}
	// `--wait` reuses `a2a await`'s poller rather than growing a second one:
	// the refusals that matter (a PR closed without merging, a required check
	// that failed) are already its state machine's, and Refresh is exactly the
	// mirror fetch whose absence let `a2a version` contradict a merged update.
	// Clear is a no-op here because this write records no pending-artifact
	// marker — it is space infrastructure, not an artifact.
	awaiter := space.NewAwaiter(h, funnelBuild())
	cmd.AwaitPR = func(awaitCtx context.Context, branch string) (space.AwaitResult, error) {
		return awaiter.Await(awaitCtx, space.AwaitRequest{
			Branch: branch,
			Repo:   repo, Credential: cred,
			Refresh: func(refreshCtx context.Context) error {
				return space.CloneOrFetch(refreshCtx, mirrorDir, ref.RepoURL, cred)
			},
			Clear: func() error { return nil },
		})
	}
	return nil
}

// spacesToCheck returns the connected space ids `space update --check` must
// judge one by one: all of them, when the call names no --space. Anything
// else, including a config that will not load, returns nil and the call
// takes the single-space path, which reports the real error.
func spacesToCheck(args []string) []string {
	if len(args) == 0 || args[0] != "update" || !boolFlagSet(args[1:], "check") || spaceFlagValue(args[1:]) != "" {
		return nil
	}
	p, err := resolvePaths()
	if err != nil {
		return nil
	}
	cfg, err := space.LoadProjectConfig(p.projectConfig)
	if err != nil {
		return nil
	}
	ids := make([]string, 0, len(cfg.Spaces))
	for _, ref := range cfg.Spaces {
		ids = append(ids, ref.ID)
	}
	return ids
}

// checkEverySpace runs the same call once per space with --space added and
// returns the worst exit code, so one space behind fails the check.
func checkEverySpace(run func([]string, io.Writer, io.Writer) int, ids, args []string, stdout, stderr io.Writer) int {
	worst := 0
	for _, id := range ids {
		call := append(append([]string{}, args...), "--space", id)
		if code := run(call, stdout, stderr); code > worst {
			worst = code
		}
	}
	return worst
}

// boolFlagSet reports whether a boolean flag is set true in args, in any of
// the spellings flag.FlagSet accepts.
func boolFlagSet(args []string, name string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		switch a {
		case "-" + name, "--" + name, "-" + name + "=true", "--" + name + "=true":
			return true
		}
	}
	return false
}

// spaceFlagValue peeks `--space <id>` / `--space=<id>` out of the sub-verb's
// own args. The command re-parses them properly with flag.FlagSet; this only
// needs the value early enough to choose which space to resolve.
func spaceFlagValue(args []string) string {
	for i, a := range args {
		if v, ok := strings.CutPrefix(a, "--space="); ok {
			return v
		}
		if v, ok := strings.CutPrefix(a, "-space="); ok {
			return v
		}
		if (a == "--space" || a == "-space") && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

// findSpace resolves an id to a connected space: an exact config id wins, and
// otherwise the one entry that recorded the id as a previous id when the rename
// heal ran — so a draft minted before `a2a space rename` still reaches its
// space. A config the heal has not reached yet still names the old id, which
// is an exact match. The lookup is space.ResolveConnectedSpace, shared with the
// MCP server (ADR-019).
func findSpace(cfg space.ProjectConfig, spaceID string) (space.Ref, bool) {
	return space.ResolveConnectedSpace(cfg, spaceID, space.RecordedPreviousIDs)
}

// connectedSpaceIDs lists the ids of every space registered in the project
// config, so `a2a new` can default the artifact's `space:` field when exactly
// one space is connected (cli.NewNewCommand, cmd_new.go).
func connectedSpaceIDs(cfg space.ProjectConfig) []string {
	ids := make([]string, 0, len(cfg.Spaces))
	for _, r := range cfg.Spaces {
		ids = append(ids, r.ID)
	}
	return ids
}

// spacesSharedWith answers, for `a2a new` with several connected spaces, which
// of them this system shares with every recipient, read from each mirror's
// manifest. A mirror that cannot be read is no candidate. "all" names no system,
// so it narrows nothing.
func spacesSharedWith(p paths, cfg space.ProjectConfig) func([]string) []string {
	return func(recipients []string) []string {
		machine, err := loadMachineConfigForWrite(p.machineConfig)
		if err != nil {
			return nil
		}
		var out []string
		for _, ref := range cfg.Spaces {
			manifest, err := loadManifest(space.ResolveMirrorLocation(p.projectRoot, ref, machine))
			if err != nil {
				// Unknown membership stays a candidate: dropping it could turn
				// an ambiguous recipient into a confident wrong fill.
				out = append(out, ref.ID)
				continue
			}
			members := map[string]bool{"all": true}
			for _, participant := range manifest.Participants {
				members[participant.System] = true
			}
			shared := members[cfg.System]
			for _, r := range recipients {
				shared = shared && members[r]
			}
			if shared {
				out = append(out, ref.ID)
			}
		}
		return out
	}
}

func loadManifest(mirrorDir string) (space.Manifest, error) {
	raw, err := fs.ReadFile(os.DirFS(mirrorDir), "space.yaml")
	if err != nil {
		return space.Manifest{}, fmt.Errorf("read space.yaml: %w", err)
	}
	return space.ParseManifest(raw)
}

// resolveCredential resolves the write credential for spaceID, honouring
// space.ResolveWriteCredential's FULL precedence: the explicit
// A2A_TOKEN_<SPACE_ID> override first, the machine-config reference
// second, the machine's own GitHub CLI login third, an actionable error
// naming what was checked last. A missing (or unparseable)
// machine-config entry is deliberately NOT an early return: exporting the
// documented env var must be sufficient on its own, or the two halves of
// the documented contract ("export this var" / "configure a reference")
// disagree — which is exactly how a fresh install ends up with a red
// `a2a doctor` next to a working shell export.
func resolveCredential(ctx context.Context, spaceID string, machine space.MachineConfig) (host.Credential, error) {
	var ref space.CredentialReference
	if refStr, ok := machine.Credentials[spaceID]; ok {
		parsed, err := space.ParseCredentialReference(refStr)
		if err != nil {
			return host.Credential{}, err
		}
		ref = parsed
	}
	return space.ResolveWriteCredential(ctx, space.CredentialEnvVar(spaceID), ref)
}

// resolveWriteCredential is the ONE place a write site decides whether it needs
// a credential, and it decides from the OPENED host: a host whose declared
// Capabilities().NeedsCredential is false (a space on this machine) gets the
// empty credential with no error, and neither resolveCredential nor its
// `gh auth token` probe runs. wanted is the verb's own policy (a read-shaped
// sub-verb passes false); a site with no such policy passes true. Every eager
// write site calls this after opening its host and never calls
// resolveCredential directly.
func resolveWriteCredential(ctx context.Context, h host.Host, wanted bool, spaceID string, machine space.MachineConfig) (host.Credential, error) {
	if !wanted || !h.Capabilities().NeedsCredential {
		return host.Credential{}, nil
	}
	return resolveCredential(ctx, spaceID, machine)
}

// readCredential is the one credential source for a MIRROR REFRESH, ahead of a
// read or a write. The space's host is asked first (no network: a GitHub host
// is built statically, a path is probed with one local git call): one that
// declares no NeedsCredential (a space on this machine) gets the empty
// credential, so `gh auth token` never runs for it. Every other space, and one
// whose host cannot be opened, resolves with resolveCredential's precedence,
// but an unresolvable credential yields the empty one instead of an error.
//
// Every read verb in this binary works today against a public space with no
// credential configured at all, so a refresh that REQUIRED one would turn a
// working setup into a broken one to buy nothing. The credential is what makes
// a PRIVATE space readable; where it is absent, git says so in the remote's
// own words and `a2a doctor` translates that into the actionable sentence.
//
// Every write path keeps going through resolveWriteCredential and keeps failing
// loudly where its host needs a credential — a write with no credential cannot succeed, and pretending otherwise would
// only move the error somewhere less informative.
func readCredential(ctx context.Context, open host.Opener, ref space.Ref, machine space.MachineConfig) host.Credential {
	if h, _, err := open(ref.RepoURL); err == nil && !h.Capabilities().NeedsCredential {
		return host.Credential{}
	}
	credential, err := resolveCredential(ctx, ref.ID, machine)
	if err != nil {
		return host.Credential{}
	}
	return credential
}

func newEngine() (*validate.Engine, error) {
	corpus, err := schema.Load()
	if err != nil {
		return nil, err
	}
	return validate.New(corpus), nil
}

func fail(stderr io.Writer, err error) int {
	_, _ = fmt.Fprintln(stderr, err)
	return 1
}

func failf(stderr io.Writer, format string, a ...any) int {
	_, _ = fmt.Fprintf(stderr, format+"\n", a...)
	return 1
}
