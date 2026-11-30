package mcp

// wire.go is internal/mcp's own DI-construction point — the mcp-side
// mirror of cmd/a2a/wire.go's config -> mirror -> funnel/store/engine
// construction (plan 14 Placement decisions, binding: duplicated, not
// shared, since an mcp server is a long-lived stdio session whose wiring
// legitimately differs from the CLI's per-invocation wiring). It does NOT
// import cmd/a2a or internal/cli.
//
// The legacy lifecycle write graph below retains its historical single-space
// construction. P6 contract operations are injected by cmd/a2a as a
// per-request router: every contract request can name its connected space,
// and ambiguous multi-space requests fail closed instead of inheriting the
// first configured connection.

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ydnikolaev/a2ahub/internal/cache"
	"github.com/ydnikolaev/a2ahub/internal/host"
	"github.com/ydnikolaev/a2ahub/internal/schema"
	"github.com/ydnikolaev/a2ahub/internal/space"
	"github.com/ydnikolaev/a2ahub/internal/validate"
	"github.com/ydnikolaev/a2ahub/internal/version"
)

const githubAPIBaseURL = "https://api.github.com"

// githubAPIEnv / githubAPIBase mirror cmd/a2a's own resolver — the MCP
// surface wires the same host against the same knob (GitHub Enterprise, and
// an e2e harness that controls the host). The duplication across the two
// wiring points is ADR-001's deliberate one: internal/mcp never imports
// internal/cli, and cmd/a2a's copy is not importable from here.
const githubAPIEnv = "A2A_GITHUB_API"

func githubAPIBase() string {
	if v := os.Getenv(githubAPIEnv); v != "" {
		return v
	}
	return githubAPIBaseURL
}

// defaultHostOpener is the fallback host.Opener used when cmd/a2a injects none
// (NewServerFromConfig, and tests): the production opener over this package's
// own GitHub API base. Production reaches it only when the MCP server starts
// with no space connected, where the per-space loop never opens a host. A space
// that needs a different host (a landing check built from internal/cli, which
// this package cannot import) always arrives through the cmd/a2a-built opener.
func defaultHostOpener() host.Opener {
	return host.NewOpener(host.OpenConfig{HTTPClient: http.DefaultClient, GitHubAPIBase: githubAPIBase()})
}

// Paths bundles the resolved config/staging locations the mcp server
// needs — mirrors cmd/a2a/wire.go's own paths struct.
type Paths struct {
	ProjectConfig string
	MachineConfig string
	ProjectRoot   string
	Staging       string
	// SkillNotice, when set, returns the installed-skill advisory or "". It is
	// wired in cmd/a2a because this package does not import the embedded tree.
	SkillNotice func() string
	// AdoptionNotice, when set, returns the repository's adoption advisory
	// or "" (D-043). Wired in cmd/a2a for the same reason as SkillNotice.
	AdoptionNotice func() string
}

// ProjectRootEnv names the directory `a2a mcp` treats as the project root,
// overriding the process's working directory.
//
// EVERY OTHER HOST SUPPLIES A CWD AND NEEDS NOTHING HERE. Claude Code and
// Codex launch an MCP server with the project as its working directory, and
// dsh's Cordis patch sets `cwd: process.cwd()` explicitly. An MCPB bundle
// cannot: the manifest format has no `cwd` field at all — `mcp_config`
// documents `command`, `args`, `env` and `platform_overrides`, nothing more
// (anthropics/mcpb MANIFEST.md, read 2026-08-30) — so the host launches the
// binary beside the unpacked bundle, where no `.a2a/` exists, and the server
// refuses on its first config read.
//
// AN ENV VAR RATHER THAN A FLAG OR AN ARGUMENT, DELIBERATELY. The launch line
// `a2a mcp` is transcribed into every plugin manifest this repository ships
// and is compared against the binary's own catalogue by
// check-plugin-manifests.sh; docs/install-contract.md fact 1 states it takes
// no arguments. Adding one for a single host's benefit would move the
// canonical line for all of them. `env` is also exactly where MCPB
// substitutes `${user_config.KEY}`, so the bundle binds a directory the host
// prompts for to this name and no verb, flag or exit code changes.
const ProjectRootEnv = "A2A_PROJECT_ROOT"

// ResolvePaths resolves Paths from the project root and the user's home
// directory — mirrors cmd/a2a/wire.go's resolvePaths. The project root is the
// working directory unless ProjectRootEnv overrides it.
func ResolvePaths() (Paths, error) {
	root, err := resolveProjectRoot()
	if err != nil {
		return Paths{}, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return Paths{}, err
	}
	return Paths{
		ProjectConfig: filepath.Join(root, ".a2a", "config.yaml"),
		MachineConfig: filepath.Join(home, ".config", "a2a", "config.yaml"),
		ProjectRoot:   root,
		Staging:       filepath.Join(root, ".a2a", "staging"),
	}, nil
}

// resolveProjectRoot reads ProjectRootEnv and VALIDATES it, because this is a
// system boundary: the value arrives from a host's install-time prompt. A
// relative or missing path here would otherwise surface much later as a
// confusing "no such file" against a path the operator never typed.
func resolveProjectRoot() (string, error) {
	override := strings.TrimSpace(os.Getenv(ProjectRootEnv))
	if override == "" {
		return os.Getwd()
	}
	if !filepath.IsAbs(override) {
		return "", fmt.Errorf("%s must be an absolute path, got %q", ProjectRootEnv, override)
	}
	// #nosec G703 -- there is no safe root to constrain this against: the value
	// IS the project root, an arbitrary directory the operator names in their own
	// environment at install time, and a2a's whole job is to work inside it. The
	// taint is the feature. What CAN be checked is checked immediately above and
	// below — absolute, present, a directory — so a bad value is refused by name
	// rather than joined into a path nobody typed.
	info, err := os.Stat(override)
	if err != nil {
		return "", fmt.Errorf("%s: %w", ProjectRootEnv, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%s is not a directory: %q", ProjectRootEnv, override)
	}
	return override, nil
}

func cacheDirOf(p Paths) string { return filepath.Join(p.ProjectRoot, ".a2a", "cache") }

// NewServerFromConfig loads the project+machine config once (a long-lived
// session's own "load config once" contract, plan 14 Brief item 5),
// builds the federated cache.Store, and accepts the work dependency graph
// composed once at cmd/a2a. That graph routes an explicit space for every
// multi-space call; MCP never composes or silently selects a space itself.
// The result is a ready-to-Serve Server with the full §7.7 tool set.
func NewServerFromConfig(ctx context.Context, p Paths, build version.Build, injectedWork ...WorkToolDeps) (*Server, error) {
	return newServerFromConfig(ctx, p, build, nil, nil, nil, injectedWork...)
}

// ContractOperationsFactory is cmd/a2a's production composition seam. It is
// invoked only after the existing bounded mirror/config wiring succeeds, so
// an unreachable space retains this constructor's read-only degradation.
type ContractOperationsFactory func(ActorResolver) (ContractToolOperations, error)

// DataOperationsFactory is cmd/a2a's production composition seam for
// a2a_data — the exact same shape as ContractOperationsFactory (an injected
// ActorResolver so cmd/a2a's factory can resolve §7.4 identity without this
// package exporting its own unexported resolveActor), invoked the same way
// (newServerFromConfig calls it with this package's own resolveActor,
// mirroring buildContractOperations(resolveActor) exactly). It differs only
// in what a nil/failing factory costs: contract operations are a hard
// dependency of the P6 grouped tool, so a failing factory there IS a
// startup failure, while a2a_data already has a shipped, named degraded
// path (DataToolDeps{}'s zero value, NewDataTool's own doc comment) — a nil
// or failing data factory therefore never fails the session, it only keeps
// a2a_data degraded. See newServerFromConfig's own handling.
type DataOperationsFactory func(ActorResolver) (DataToolDeps, error)

// NewServerFromConfigWithContractOperations is the production constructor
// used by cmd/a2a for callers not yet supplying data operations. P6
// filesystem/Git/domain adapters are composed at cmd/a2a and injected here;
// internal/mcp owns only transport registration. It delegates to
// NewServerFromConfigWithOperations with a nil data factory, so a2a_data
// stays degraded exactly as it did before that constructor existed.
func NewServerFromConfigWithContractOperations(ctx context.Context, p Paths, build version.Build, work WorkToolDeps, buildContractOperations ContractOperationsFactory) (*Server, error) {
	return NewServerFromConfigWithOperations(ctx, p, build, work, buildContractOperations, nil, nil)
}

// NewServerFromConfigWithOperations is the production constructor used by
// cmd/a2a once a data operations factory is available, threading BOTH
// contract and data dependencies. P6/data filesystem/Git/domain adapters are
// composed at cmd/a2a and injected here; internal/mcp owns only transport
// registration.
//
// open resolves each connected space's host (one per space); cmd/a2a builds it
// once and injects it, the way it injects the two factories. A nil open falls
// back to the package's default GitHub opener.
func NewServerFromConfigWithOperations(ctx context.Context, p Paths, build version.Build, work WorkToolDeps, buildContractOperations ContractOperationsFactory, buildDataOperations DataOperationsFactory, open host.Opener) (*Server, error) {
	if buildContractOperations == nil {
		return nil, fmt.Errorf("mcp: production contract dependency factory must be injected by cmd/a2a")
	}
	return newServerFromConfig(ctx, p, build, buildContractOperations, buildDataOperations, open, work)
}

func newServerFromConfig(ctx context.Context, p Paths, build version.Build, buildContractOperations ContractOperationsFactory, buildDataOperations DataOperationsFactory, open host.Opener, injectedWork ...WorkToolDeps) (*Server, error) {
	if open == nil {
		open = defaultHostOpener()
	}
	cfg, err := space.LoadProjectConfig(p.ProjectConfig)
	if err != nil {
		return nil, fmt.Errorf("mcp: load project config: %w", err)
	}
	machine, err := space.LoadMachineConfig(p.MachineConfig)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("mcp: load machine config: %w", err)
	}

	store, err := buildStore(cfg, machine, p, build, open)
	if err != nil {
		return nil, fmt.Errorf("mcp: %w", err)
	}

	registry := NewRegistry()
	// EVERY tool carries the update advisory, not just a2a_read. Applied here,
	// at construction, so no future registration can miss it.
	withUpdate, withSkill, withAdoption := updateNoticeDecorator(store), noticeDecorator(p.SkillNotice), noticeDecorator(p.AdoptionNotice)
	registry.Decorate(func(inner HandlerFunc) HandlerFunc { return withAdoption(withSkill(withUpdate(inner))) })
	if len(cfg.Spaces) == 0 {
		// No connected space yet: the space-free tools still work (over zero
		// mirrors, cache.Store's own tolerant-of-absent-config contract);
		// write tools have nothing to target, so this phase registers
		// none — mirrors the CLI's own "no connected space" refusal, just
		// surfaced as an absent tool rather than a runtime error.
		registerSpaceFree(registry, store, AdaptDeps{BinaryVersion: build.Version, ProjectConfigPath: p.ProjectConfig})
		return NewServer(registry, "a2a-mcp", build.Version, nil), nil
	}
	if len(injectedWork) != 1 {
		return nil, fmt.Errorf("mcp: production work dependencies must be injected by cmd/a2a")
	}
	workDeps := injectedWork[0]
	workTool, err := NewWorkTool(workDeps)
	if err != nil {
		return nil, err
	}
	var contractOperations ContractToolOperations
	if buildContractOperations != nil {
		contractOperations, err = buildContractOperations(resolveActor)
		if err != nil {
			return nil, fmt.Errorf("mcp: build contract dependencies: %w", err)
		}
		if !contractOperations.complete() {
			return nil, fmt.Errorf("mcp: production contract dependencies are incomplete")
		}
	}
	var dataOperations DataToolDeps
	if buildDataOperations != nil {
		dataOperations, err = buildDataOperations(resolveActor)
		if err != nil {
			// Unlike contract operations above, a2a_data has a shipped,
			// named degraded path (DataOperationsFactory's own doc
			// comment): the error is reported to stderr and swallowed
			// rather than failing the whole session.
			fmt.Fprintf(os.Stderr,
				"a2a mcp: a2a_data unavailable — could not build data dependencies (%v); serving it degraded.\n", err)
			dataOperations = DataToolDeps{}
		}
	}

	write, submitDeps, newDeps, err := buildWriteDeps(ctx, cfg, machine, p, build, open)
	if err != nil {
		// An unreachable space must not cost the agent its READ tools.
		//
		// buildWriteDeps clones or fetches the mirror, so a network blip, an
		// expired credential, or a laptop on a plane made the whole server
		// fail to START — while every read tool needs nothing but the local
		// mirror that is already on disk. The CLI's own read path has made
		// the opposite choice since CC-092 (buildStore is explicitly tolerant
		// of an absent config, absent spaces, absent machine config), and
		// this is the same judgement: a degraded session that can still tell
		// you what your counterparty sent beats a session that will not open.
		//
		// The degradation is NAMED, not silent — an agent whose write tools
		// simply were not registered would otherwise report "unknown tool"
		// and have no idea why. stderr is safe: stdout is the JSON-RPC
		// channel and this package never writes there.
		fmt.Fprintf(os.Stderr,
			"a2a mcp: write tools unavailable — could not reach the space (%v).\n"+
				"a2a mcp: serving local read/contract tools over the mirror; re-start once the space is reachable.\n", err)
		registerSpaceFree(registry, store, AdaptDeps{BinaryVersion: build.Version, ProjectConfigPath: p.ProjectConfig})
		registry.Register(workTool)
		if contractOperations.complete() {
			ref := cfg.Spaces[0]
			registerContractTool(registry, NewDeps{
				StagingDir: p.Staging, OwnSystem: cfg.System, Now: time.Now, Entropy: rand.Reader,
				ResolveActor: resolveActor, WriteFile: os.WriteFile,
			}, ContractDeps{
				WriteDeps: WriteDeps{
					MirrorDir: space.ResolveMirrorLocation(p.ProjectRoot, ref, machine), RepoURL: ref.RepoURL,
					SpaceID: ref.ID, OwnSystem: cfg.System, ResolveActor: resolveActor,
				},
				StagingDir: p.Staging, Publication: contractOperations.Publication,
				Materialize: contractOperations.Materialize, Check: contractOperations.Check,
				Inspection: contractOperations.Inspection,
			}, true)
		}
		return NewServer(registry, "a2a-mcp", build.Version, nil), nil
	}
	// P7 (one agent, one space): EVERY write family now resolves its own
	// target per call, so this install is no longer how a multi-space
	// session behaves — it is the backstop underneath them.
	//
	//   a2a_submit          reads the draft envelope's own `space:`
	//   a2a_lifecycle       derives from the ids the call carries
	//   a2a_exchange        derives from parent_ids / targets / ids
	//   a2a_contract legacy takes the explicit "space" input its own P6
	//                       siblings already take (a contract commits to
	//                       <slug>/provides/<name>/contract.md, not
	//                       "<id>.md", so deriving is unavailable there)
	//
	// Each of those resolves BEFORE its first mirror read and receives a
	// per-space WriteDeps carrying that space's REAL funnel — buildWriteDeps
	// stores its per-space builds by VALUE, so the mutation below cannot
	// reach them. What is left refusing here is a write that resolved
	// nothing: a handler added later without a resolve call, or a path none
	// of the four shapes above covers. That is the property worth keeping —
	// a new write tool's default is REFUSAL, not a silent landing in
	// Spaces[0], which is how this defect was born. A single connected
	// space is untouched (US-2, no default, ever).
	if len(cfg.Spaces) > 1 {
		write.Funnel = ambiguousSpaceFunnel{connected: spaceIDs(cfg.Spaces)}
	}
	registry = BuildRegistryWithOperations(store, write, submitDeps, newDeps, contractOperations, dataOperations,
		AdaptDeps{BinaryVersion: build.Version, ProjectConfigPath: p.ProjectConfig}, workDeps)
	srv := NewServer(registry, "a2a-mcp", build.Version, nil)

	// The session refreshes its mirror before every non-contract write/read
	// tool call. P6 contract reads are explicitly offline, while contract
	// publish freezes its candidate before its shared service refreshes main;
	// refreshing the grouped contract tool here would violate both contracts.
	// Without this hook for the remaining tools,
	// the CloneOrFetch above is the ONLY one the process ever runs: every
	// later call — including the legality fold that decides whether a
	// transition is legal — reads a working tree frozen at server start.
	//
	// The refresh takes the mirror's own lock and releases it before the
	// funnel acquires its own, so the two holds are sequential and cannot
	// nest (internal/space/mirrorlock.go's budget doc spells out why that
	// matters).
	//
	// P7: SetPreCall only ever receives the tool NAME, never the call's
	// arguments, so it cannot single out the one space a multi-space call
	// actually named even where a tool has a "space" field. Refreshing
	// EVERY connected space's mirror before every non-work/non-contract
	// call is therefore both the safe and the only available answer here —
	// the single-space case loops once and behaves exactly as before,
	// while a two-space session no longer leaves the SECOND space's mirror
	// frozen at server start for the life of the process (the same
	// Spaces[0]-only root cause this phase closes for writes, just on the
	// read-refresh seam instead of the write-funnel one).
	refreshSpaces := append([]space.Ref(nil), cfg.Spaces...)
	// The refresh asks the same gated resolver as the read Store: a space on
	// this machine needs no credential, so a tool call there execs no gh.
	refreshCredential := lazyReadCredential(cfg, machine, open)
	srv.SetPreCall(func(ctx context.Context, tool string) error {
		if tool == WorkToolName || tool == "a2a_contract" {
			return nil
		}
		for _, ref := range refreshSpaces {
			dir := space.ResolveMirrorLocation(p.ProjectRoot, ref, machine)
			if err := space.CloneOrFetch(ctx, dir, ref.RepoURL, refreshCredential(ctx, ref.ID)); err != nil {
				return err
			}
		}
		return nil
	})
	return srv, nil
}

// buildStore builds the read Store. It resolves NO credential: a connected
// space's `cmd:` reference (what `a2a connect` seeds is `cmd:gh auth token`)
// would otherwise exec gh on every store build, which every MCP read triggers.
// The Store asks lazyReadCredential only at the moment it actually fetches.
func buildStore(cfg space.ProjectConfig, machine space.MachineConfig, p Paths, build version.Build, open host.Opener) (*cache.Store, error) {
	mirrors := make([]cache.SpaceMirror, 0, len(cfg.Spaces))
	for _, ref := range cfg.Spaces {
		dir := space.ResolveMirrorLocation(p.ProjectRoot, ref, machine)
		var manifest space.Manifest
		if raw, err := os.ReadFile(filepath.Join(dir, "space.yaml")); err == nil {
			if m, merr := space.ParseManifest(raw); merr == nil {
				manifest = m
			}
		}
		mirrors = append(mirrors, cache.SpaceMirror{
			SpaceID: ref.ID, Dir: dir, RepoURL: ref.RepoURL,
			Manifest: manifest,
		})
	}
	store := cache.NewStore(cfg.System, cacheDirOf(p), mirrors, time.Now, 0)
	store.SetCredentialResolver(lazyReadCredential(cfg, machine, open))
	// P19: a2a_read surfaces the update advisory on its text body from this
	// store's UpdateNotice (checker inert here — MCP reads are cache-read-only
	// for the notice per T3; sync/statusline/update --check refresh the cache).
	cache.ConfigureUpdateNotice(store, build, machine.Defaults)
	return store, nil
}

// buildWriteDeps builds a per-space dependency set for EVERY connected
// space, then returns Spaces[0]'s own set — mirrors cmd/a2a/wire.go's own
// resolveLifecycleDeps for a single, statically-chosen space (this file's
// own deviation, see the doc comment above), which is why every eager
// caller (wire.go:191's degraded path, the len(cfg.Spaces) == 1 install
// path below) still sees exactly what it did before this wave.
//
// When more than one space is connected, the returned WriteDeps also
// carries ResolveSpace/SpaceOfArtifacts closures over every OTHER space's
// built set — the per-call seam the NEXT wave's handlers consume. Nothing
// calls them yet: ambiguousSpaceFunnel below still refuses every legacy
// write exactly as before, and ONLY Spaces[0]'s build failing changes what
// the caller sees (a DIFFERENT space's build failure is stored and surfaced
// only if THAT space is later resolved — never at server start, never for
// the space actually in use).
func buildWriteDeps(ctx context.Context, cfg space.ProjectConfig, machine space.MachineConfig, p Paths, build version.Build, open host.Opener) (WriteDeps, SubmitDeps, NewDeps, error) {
	corpus, err := schema.Load()
	if err != nil {
		return WriteDeps{}, SubmitDeps{}, NewDeps{}, err
	}
	engine := validate.New(corpus)

	// spaceBuild is this function's own per-space result — a VALUE (not a
	// pointer) so bySpace's entries are independent copies. That matters:
	// wire.go's len(cfg.Spaces) > 1 install path below mutates the RETURNED
	// write's Funnel field (write.Funnel = ambiguousSpaceFunnel{...}) after
	// this function returns. A pointer map would alias that mutation into
	// every space's stored build, so a later ResolveSpace(otherSpaceID) call
	// would hand back the funnel that refuses everything instead of the real
	// one — silently breaking the very seam this wave ships. Value semantics
	// make that impossible: mutating the copy returned to the caller cannot
	// reach bySpace's own stored copies.
	type spaceBuild struct {
		write   WriteDeps
		submit  SubmitDeps
		newDeps NewDeps
		err     error
	}
	bySpace := make(map[string]spaceBuild, len(cfg.Spaces))
	for _, ref := range cfg.Spaces {
		write, submitDeps, newDeps, buildErr := buildWriteDepsForSpace(ctx, cfg, machine, p, build, ref, engine, open)
		bySpace[ref.ID] = spaceBuild{write: write, submit: submitDeps, newDeps: newDeps, err: buildErr}
	}

	primary := bySpace[cfg.Spaces[0].ID]
	if primary.err != nil {
		// Spaces[0] is the only build this function's caller reads
		// synchronously (wire.go:191's degraded path) — a DIFFERENT
		// connected space failing here must cost that caller nothing, so
		// only Spaces[0]'s own error is returned.
		return WriteDeps{}, SubmitDeps{}, NewDeps{}, primary.err
	}

	if len(cfg.Spaces) > 1 {
		connected := spaceIDs(cfg.Spaces)
		// A renamed space is still reachable by the id it carried before: the
		// same lookup the CLI uses (space.ResolveConnectedSpace, ADR-019), so a
		// caller holding the old id, or a config `a2a sync` has not healed,
		// reaches the same space on both surfaces. An exact id never changes.
		resolveAlias := func(id string) string {
			ref, ok := space.ResolveConnectedSpace(cfg, id, func(r space.Ref) []string {
				return space.MirrorPreviousIDs(space.ResolveMirrorLocation(p.ProjectRoot, r, machine))
			})
			if !ok {
				return id
			}
			return ref.ID
		}
		primary.write.ResolveSpace = func(spaceID string) (WriteDeps, error) {
			if spaceID == "" {
				return WriteDeps{}, fmt.Errorf(
					"mcp: space is required when multiple spaces are connected; connected spaces are %s",
					strings.Join(connected, ", "))
			}
			b, ok := bySpace[resolveAlias(spaceID)]
			if !ok {
				return WriteDeps{}, fmt.Errorf(
					"mcp: space %q is not connected; connected spaces are %s", spaceID, strings.Join(connected, ", "))
			}
			if b.err != nil {
				// Surfaced only because THIS space is the one targeted — see
				// this function's own doc comment.
				return WriteDeps{}, b.err
			}
			return b.write, nil
		}
		// SubmitDeps' own resolver — mirrors primary.write.ResolveSpace above
		// exactly (same refusals, same wording), but binds bySpace[id].submit
		// so a resolved call's Legality is that space's own mirror-bound
		// build, not Spaces[0]'s (tools_submit.go's SubmitDeps.ResolveSpace
		// doc comment spells out the trap this closes).
		primary.submit.ResolveSpace = func(spaceID string) (SubmitDeps, error) {
			if spaceID == "" {
				return SubmitDeps{}, fmt.Errorf(
					"mcp: space is required when multiple spaces are connected; connected spaces are %s",
					strings.Join(connected, ", "))
			}
			b, ok := bySpace[resolveAlias(spaceID)]
			if !ok {
				return SubmitDeps{}, fmt.Errorf(
					"mcp: space %q is not connected; connected spaces are %s", spaceID, strings.Join(connected, ", "))
			}
			if b.err != nil {
				// Surfaced only because THIS space is the one targeted — see
				// this function's own doc comment.
				return SubmitDeps{}, b.err
			}
			return b.submit, nil
		}
		// The cross-space id-resolution walk itself is
		// cache.ResolveArtifactSpace — the ONE rule the CLI surface's own
		// per-space-target resolution also delegates to now (ADR-019's sixth
		// instance, no-silent-yes-2026-08 P2a). A batch id NO connected
		// space's mirror holds refuses REF-025 (schemas/errors/v1/
		// registry.yaml), naming the id and every space searched, rather
		// than the bare "no connected space's mirror holds" phrase this
		// closure used to construct itself.
		primary.write.SpaceOfArtifacts = func(ids []string) (string, error) {
			resolvedSpace, resolvedID := "", ""
			for _, id := range ids {
				mirrorOf := func(r space.Ref) string {
					return space.ResolveMirrorLocation(p.ProjectRoot, r, machine)
				}
				ref, err := cache.ResolveArtifactSpace(cfg.Spaces, mirrorOf, id)
				var missing *cache.ArtifactSpaceNotFoundError
				if errors.As(err, &missing) {
					// The walk reads each mirror as of its last sync; the id may
					// have landed since.
					ferr := cache.FetchMirrorsForLookup(ctx, cfg.Spaces, mirrorOf, func(r space.Ref) host.Credential {
						return readMirrorCredential(ctx, r.ID, machine)
					})
					ref, err = cache.ResolveArtifactSpace(cfg.Spaces, mirrorOf, id)
					if err != nil && ferr != nil {
						return "", fmt.Errorf("mcp: %w (searched without a fresh copy of every space: %w)", err, ferr)
					}
				}
				if err != nil {
					return "", fmt.Errorf("mcp: %w", err)
				}
				if resolvedSpace == "" {
					resolvedSpace, resolvedID = ref.ID, id
					continue
				}
				if ref.ID != resolvedSpace {
					return "", fmt.Errorf(
						"mcp: batch spans multiple spaces: %s resolves to %q, %s resolves to %q — one call targets one space",
						resolvedID, resolvedSpace, id, ref.ID)
				}
			}
			return resolvedSpace, nil
		}
	}

	return primary.write, primary.submit, primary.newDeps, nil
}

// cloneOrFetchForBuild is buildWriteDepsForSpace's own injected mirror-sync
// primitive — defaults to space.CloneOrFetch; SetCloneOrFetchForBuildTest
// overrides it so a test can prove buildWriteDepsSpaceTimeout's own bound
// (agent-exchange-2026-08 spec 04 AC 6) without a real stalling git
// process. Mirrors internal/cache's own SetCloneOrFetchForTest seam
// (internal/cache/store.go) — this package's free-function equivalent,
// since buildWriteDepsForSpace has no long-lived object to hang the
// override on.
var cloneOrFetchForBuild = space.CloneOrFetch

// buildWriteDepsSpaceTimeout bounds how long buildWriteDepsForSpace's own
// mirror sync waits on ANY ONE connected space before giving up (spec 04 AC
// 6: "the per-space mirror fetch is bounded"). Before this bound existed,
// buildWriteDeps' own per-space loop (bySpace, above) called this function
// once per connected space with the caller's UNBOUNDED ctx — a single
// stalling space, primary or not, blocked session start indefinitely,
// because the loop populates every space's own bySpace entry before it
// ever reads primary.err.
//
// Sized larger than internal/cache/refresh.go's own perMirrorTimeout (5s):
// that bound is calibrated for a REFRESH ONLY — SyncIfStale's own doc
// comment states it never first-clones. This call DOES first-clone, at
// session start, which can legitimately take much longer than a fetch.
var buildWriteDepsSpaceTimeout = 30 * time.Second

// SetBuildWriteDepsSpaceTimeoutForTest overrides buildWriteDepsSpaceTimeout
// for the life of a test — mirrors internal/cache's own
// SetSyncBudgetsForTest. Returns a restore func; callers defer it.
func SetBuildWriteDepsSpaceTimeoutForTest(d time.Duration) func() {
	prev := buildWriteDepsSpaceTimeout
	buildWriteDepsSpaceTimeout = d
	return func() { buildWriteDepsSpaceTimeout = prev }
}

// SetCloneOrFetchForBuildTest overrides cloneOrFetchForBuild for the life of
// a test. Returns a restore func; callers defer it.
func SetCloneOrFetchForBuildTest(f func(ctx context.Context, dir, repoURL string, credential host.Credential) error) func() {
	prev := cloneOrFetchForBuild
	cloneOrFetchForBuild = f
	return func() { cloneOrFetchForBuild = prev }
}

// buildWriteDepsForSpace resolves ONE connected space's mirror (cloning/
// fetching it if needed), credential, and repo facts, then builds
// WriteDeps/SubmitDeps/NewDeps over it. engine is built once by
// buildWriteDeps' caller and shared across every space, rather than
// reloading the embedded schema corpus once per connected space.
//
// The mirror sync itself runs under its OWN context.WithTimeout, derived
// from ctx (buildWriteDepsSpaceTimeout, above) — bounded per spec 04 AC 6.
// buildWriteDeps' own bySpace/primary split (unchanged by this) is what
// keeps a NON-primary space's resulting error stored-not-fatal: a timeout
// here on a non-primary space becomes exactly the same
// "space-two: mirror sync failed: ...: context deadline exceeded" shape
// TestBuildWriteDepsFailingSpaceSurfacesErrorOnlyWhenResolved already pins
// for an unreachable-origin failure, surfaced only when that space is
// later resolved. A timeout on the PRIMARY space remains fatal, exactly as
// an unreachable primary already was before this bound existed.
func buildWriteDepsForSpace(ctx context.Context, cfg space.ProjectConfig, machine space.MachineConfig, p Paths, build version.Build, ref space.Ref, engine *validate.Engine, open host.Opener) (WriteDeps, SubmitDeps, NewDeps, error) {
	mirrorDir := space.ResolveMirrorLocation(p.ProjectRoot, ref, machine)
	fetchCtx, cancel := context.WithTimeout(ctx, buildWriteDepsSpaceTimeout)
	fetchErr := cloneOrFetchForBuild(fetchCtx, mirrorDir, ref.RepoURL, readMirrorCredential(ctx, ref.ID, machine))
	cancel()
	if fetchErr != nil {
		return WriteDeps{}, SubmitDeps{}, NewDeps{}, fmt.Errorf("mirror sync failed: %w", fetchErr)
	}
	// Derived from the mirror's own refs/remotes/origin/HEAD, just fetched
	// above (no-silent-yes-2026-08 P2b) — never a hardcoded "main". A remote
	// that publishes no HEAD refuses REF-026 here rather than silently
	// writing at a branch nobody named.
	baseBranch, err := space.ResolveBaseBranch(ctx, mirrorDir)
	if err != nil {
		return WriteDeps{}, SubmitDeps{}, NewDeps{}, fmt.Errorf("space %q: %w", ref.ID, err)
	}
	manifestRaw, err := os.ReadFile(filepath.Join(mirrorDir, "space.yaml"))
	if err != nil {
		return WriteDeps{}, SubmitDeps{}, NewDeps{}, fmt.Errorf("read space.yaml: %w", err)
	}
	manifest, err := space.ParseManifest(manifestRaw)
	if err != nil {
		return WriteDeps{}, SubmitDeps{}, NewDeps{}, fmt.Errorf("parse manifest: %w", err)
	}

	// The host is opened FIRST: whether a write needs a credential at all is
	// the host's own declaration, and a host that needs none (a space on this
	// machine) must not be made to resolve one.
	h, repo, err := open(ref.RepoURL)
	if err != nil {
		return WriteDeps{}, SubmitDeps{}, NewDeps{}, err
	}
	var cred host.Credential
	if h.Capabilities().NeedsCredential {
		// The machine-config reference is OPTIONAL: the explicit
		// A2A_TOKEN_<SPACE_ID> override is precedence step (a) and must be
		// sufficient on its own (same contract as cmd/a2a's own
		// resolveCredential — an unresolvable credential then reports what it
		// checked, rather than pre-empting the check).
		var credRef space.CredentialReference
		if credRefStr, ok := machine.Credentials[ref.ID]; ok {
			parsed, perr := space.ParseCredentialReference(credRefStr)
			if perr != nil {
				return WriteDeps{}, SubmitDeps{}, NewDeps{}, perr
			}
			credRef = parsed
		}
		cred, err = space.ResolveWriteCredential(ctx, space.CredentialEnvVar(ref.ID), credRef)
		if err != nil {
			return WriteDeps{}, SubmitDeps{}, NewDeps{}, err
		}
	}

	resolver := NewMirrorResolver(mirrorDir, manifest)
	legality := NewLegalityAdapter(mirrorDir, cfg.System, manifest)
	validator := NewSubmitValidatorAdapter(engine, cfg.System, resolver, legality)
	funnel := space.NewWriteFunnel(h, validator, build)

	hostCfg := SubmitHostConfig{
		RemoteURL: ref.RepoURL, Repo: repo,
		BaseBranch: baseBranch, Credential: cred,
		CommitAuthorName: cfg.System, CommitAuthorEmail: cfg.System + "@a2a.local",
	}
	caps := h.Capabilities()
	write := WriteDeps{
		Funnel: funnel, MirrorDir: mirrorDir, RepoURL: ref.RepoURL, SpaceID: ref.ID, OwnSystem: cfg.System,
		Manifest: manifest, HostCfg: hostCfg, ResolveActor: resolveActor, HostCaps: &caps,
		Now: time.Now, Entropy: rand.Reader, ReadFile: os.ReadFile,
	}
	submitDeps := SubmitDeps{WriteDeps: write, StagingDir: p.Staging, Legality: legality}
	newDeps := NewDeps{
		StagingDir: p.Staging, OwnSystem: cfg.System, Now: time.Now, Entropy: rand.Reader,
		ResolveActor: resolveActor, WriteFile: os.WriteFile,
	}
	return write, submitDeps, newDeps, nil
}

// ambiguousSpaceFunnel refuses a write instead of silently landing it in
// cfg.Spaces[0] (P7). It is WriteDeps.Funnel's sole consumer-facing seam
// (internal/mcp/eventdoc.go's WriteDeps.submit calls Funnel.Submit exactly
// once), which is what let P7's first pass close the defect for every legacy
// write tool at once without touching a single handler file.
//
// It is now the BACKSTOP, not the behaviour: every write family resolves its
// own target per call and gets that space's real funnel, so this one is
// reached only by a write that resolved nothing. Keeping it means a write
// tool added later without a resolve call fails closed — see the install
// site's own comment for the four shapes that do resolve.
type ambiguousSpaceFunnel struct {
	connected []string
}

func (f ambiguousSpaceFunnel) Submit(context.Context, space.SubmitRequest) (space.WriteResult, error) {
	return space.WriteResult{}, fmt.Errorf(
		"mcp: space is required when multiple spaces are connected; connected spaces are %s",
		strings.Join(f.connected, ", "))
}

// spaceIDs extracts each connected space's id, in cfg.Spaces' own order.
func spaceIDs(refs []space.Ref) []string {
	ids := make([]string, len(refs))
	for i, ref := range refs {
		ids[i] = ref.ID
	}
	return ids
}

// lazyReadCredential is the read Store's mirror-refresh credential source,
// called only when a fetch runs. It mirrors cmd/a2a's lazyReadCredential: the
// space's host is opened first (no network) and a host whose declared
// Capabilities().NeedsCredential is false (a space on this machine) gets the
// empty credential, so `gh auth token` never runs for it. Every other space,
// and any space whose host cannot be opened, resolves through
// readMirrorCredential exactly as the eager read side did.
func lazyReadCredential(cfg space.ProjectConfig, machine space.MachineConfig, open host.Opener) func(context.Context, string) host.Credential {
	urls := make(map[string]string, len(cfg.Spaces))
	for _, ref := range cfg.Spaces {
		urls[ref.ID] = ref.RepoURL
	}
	return func(ctx context.Context, spaceID string) host.Credential {
		if h, _, err := open(urls[spaceID]); err == nil && !h.Capabilities().NeedsCredential {
			return host.Credential{}
		}
		return readMirrorCredential(ctx, spaceID, machine)
	}
}

// readMirrorCredential resolves the credential a MIRROR REFRESH should carry
// for spaceID, degrading to the empty credential when none resolves.
//
// It is deliberately the lenient sibling of buildWriteDeps' own
// space.ResolveCredential call, which returns its error: a write with no
// credential cannot work, while a read with no credential works against every
// public space and must keep doing so. The private case is what the
// credential buys, and its absence surfaces as git's own error rather than as
// a refusal to start the session.
func readMirrorCredential(ctx context.Context, spaceID string, machine space.MachineConfig) host.Credential {
	var ref space.CredentialReference
	if raw, ok := machine.Credentials[spaceID]; ok {
		parsed, err := space.ParseCredentialReference(raw)
		if err != nil {
			return host.Credential{}
		}
		ref = parsed
	}
	credential, err := space.ResolveCredential(ctx, space.CredentialEnvVar(spaceID), ref)
	if err != nil {
		return host.Credential{}
	}
	return credential
}
