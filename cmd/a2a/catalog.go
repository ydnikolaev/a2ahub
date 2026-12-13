package main

import (
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"sort"
	"strings"

	"github.com/ydnikolaev/a2ahub/internal/cache"
	"github.com/ydnikolaev/a2ahub/internal/cli"
	"github.com/ydnikolaev/a2ahub/internal/datapackage"
	"github.com/ydnikolaev/a2ahub/internal/fold"
	"github.com/ydnikolaev/a2ahub/internal/html"
	"github.com/ydnikolaev/a2ahub/internal/mcp"
	"github.com/ydnikolaev/a2ahub/internal/operational"
	"github.com/ydnikolaev/a2ahub/internal/pendency"
	"github.com/ydnikolaev/a2ahub/internal/sensitive"
	"github.com/ydnikolaev/a2ahub/internal/skillcoverage"
	"github.com/ydnikolaev/a2ahub/internal/workreport"
)

// catalog.go implements the hidden `a2a __catalog` verb (spec 13 §11
// wave-7 amendment: "catalog seam RESOLVED to cmd/a2a-only"). It prints a
// deterministic markdown projection of every CLI verb (§7.2 dispatch
// surface) and every MCP tool (§7.7) to stdout, built entirely by
// constructing the SAME cli.Command / mcp.Registry types the binary
// already wires — never a second, hand-maintained catalog.
//
// The MCP half reuses cmd/a2a/mcp_parity_test.go's emptyRegistry() nil/
// stub-dep pattern verbatim. The CLI half applies the identical idea to
// internal/cli's own Command constructors: each is built with nil/zero
// dependencies purely to read Name()+Synopsis() — no handler or
// dependency is ever invoked, so a nil *cache.Store / lifecycleDeps{} /
// nil interface is always safe here.
//
// skill/a2ahub/reference/commands.md is this verb's committed, byte-for-
// byte output (regenerated via `go run ./cmd/a2a __catalog`); the
// skill-drift CI job (spec 13 T4/T5) regenerates and diffs it.

// catalogHandTypedSynopsis carries the ONLY three hand-typed synopses in
// this file: dispatch verbs with no cli.Command to read Synopsis() from.
// version prints a build stamp; mcp serves the JSON-RPC session for the
// life of the process; __catalog is this verb itself (self-referencing —
// it cannot construct-and-read its own Synopsis()).
var catalogHandTypedSynopsis = map[string]string{
	"version":   "binary, release and per-space versions, and whether an update is available (alias: --version, -v)",
	"mcp":       "serve the §7.7 MCP tool surface over stdio JSON-RPC",
	"__catalog": "print this generated command/MCP catalog (hidden, machine-consumed)",
}

// catalogCommandRow is one "## Commands" section row.
type catalogCommandRow struct {
	Name     string
	Synopsis string
}

// catalogCommandRows builds every "## Commands" row, sorted by name:
// buildCommands() keys, each read from a nil/stub-dep cli.Command
// construction (never re-typed); `contract` EXPANDED to `contract <sub>`
// rows from cli.ContractSubcommands() (its own doc comment: the ONLY
// machine-enumerable home of the contract sub-verbs — mirrors
// mcp_parity_test.go's designatedCLIVerbs() two-level shape); and the 3
// catalogHandTypedSynopsis entries for verbs with no cli.Command.
//
// The separator is a SPACE, and it used to be a hyphen. That rendered seven
// names — `contract-publish`, `contract-adopt`, … — that the dispatcher
// answers with `unknown command`: `contract` is a single dispatch key whose
// sub-verb is its first ARGUMENT, never part of the verb's own name. This
// catalog is the machine-consumed one (it IS
// skill/a2ahub/reference/commands.md, shipped into every consumer repo), so
// an agent reading it typed a command that does not exist, and
// skill/a2ahub/loops.md had propagated one of them into prose.
//
// The `skill-drift` CI gate could not see it: it regenerates this file from
// this same function and byte-diffs, so it proves the committed copy is
// current, never that what it advertises is real. TestEveryCatalogNameIsDispatchable
// (catalog_test.go) is the guard that checks the thing that actually matters.
func catalogCommandRows() []catalogCommandRow {
	var rows []catalogCommandRow
	for name := range buildCommands() {
		if name == "contract" {
			for _, sub := range cli.ContractSubcommands() {
				rows = append(rows, catalogCommandRow{Name: "contract " + sub.Name, Synopsis: sub.Synopsis})
			}
			continue
		}
		if name == "data" {
			// Expanded like `contract`: one row per sub-verb, from the same
			// cli.DataSubcommands() the MCP parity gate reads. A single flat
			// `data` row could not name `--for` or `request`, and the catalog
			// is the file every consumer agent reads for the exact flags.
			for _, sub := range cli.DataSubcommands() {
				rows = append(rows, catalogCommandRow{Name: "data " + sub.Name, Synopsis: sub.Synopsis})
			}
			continue
		}
		if synopsis, ok := catalogHandTypedSynopsis[name]; ok {
			rows = append(rows, catalogCommandRow{Name: name, Synopsis: synopsis})
			continue
		}
		cmd, ok := catalogCLICommand(name)
		if !ok {
			// Every buildCommands() key not handled above MUST resolve to a
			// real cli.Command — a gap here is exactly the drift the
			// name-parity guard (catalog_test.go) exists to catch.
			// Panicking at generation time (this closure only runs inside
			// `a2a __catalog` / its tests, never a real user's other verb
			// invocation) surfaces a missing case immediately instead of
			// silently omitting a row.
			panic(fmt.Sprintf("a2a __catalog: no cli.Command construction for dispatch verb %q", name))
		}
		rows = append(rows, catalogCommandRow{Name: cmd.Name(), Synopsis: cmd.Synopsis()})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
	return rows
}

// catalogCLICommand constructs verb name's cli.Command with nil/stub deps
// (the P14 emptyRegistry() precedent) purely to read Name()+Synopsis() —
// no handler/dependency is ever invoked. contract/version/mcp/__catalog
// are handled by catalogCommandRows' own caller-side special cases and
// never reach here. The read verbs (readVerbs()) and lifecycle verbs
// (lifecycleVerbs()) are constructed via wire.go's own maps — reused, not
// re-listed — so this switch only covers the verbs wire.go builds inline.
func catalogCLICommand(name string) (cli.Command, bool) {
	switch name {
	case "init":
		return cli.NewInitCommand(""), true
	case "template":
		return cli.NewTemplateCommand(), true
	case "space":
		// Nil template FS / empty version: the catalog only reads Name() +
		// Synopsis(), never scaffolds.
		return cli.NewSpaceCommand(nil, ""), true
	case "skill":
		return cli.NewSkillCommand(nil, ""), true
	case "completion":
		return cli.NewCompletionCommand(nil, nil), true
	case "notifications":
		return cli.NewNotificationsCommand(nil), true
	case "notify":
		// space-notify-2026-08 P3: no dependencies to nil out — NewNotifyCommand()
		// wires its own gitDiffNameOnly/time.Now, matching "template"'s own
		// zero-config shape. The catalog path only reads Name()+Synopsis().
		return cli.NewNotifyCommand(), true
	case "connect":
		return cli.NewConnectCommand("", "", ""), true
	case "disconnect":
		return cli.NewDisconnectCommand("", "", "", nil), true
	case "new":
		return cli.NewNewCommand("", "", nil, nil), true
	case "validate":
		return cli.NewValidateCommand(nil, ""), true
	case "sync":
		return cli.NewSyncCommand("", "", "", nil), true
	case "attach":
		// Nil bounds/staging: like "data" below, the catalog path reads only
		// Name()+Synopsis(). `attach` is a designated TOP-LEVEL verb rather
		// than a `data` sub-action deliberately — P4's plan argues
		// attachment is a first-class act, and the parity gate is a reason
		// to ship both halves together, not to hide it inside a subsystem.
		return cli.NewAttachCommand("", datapackage.Bounds{}, nil), true
	case "fetch":
		// Nil ops: like "attach" above, the catalog path reads only
		// Name()+Synopsis(). P10 (agent-exchange-2026-08) spec 10 §3 seam
		// 6: a designated TOP-LEVEL verb (`a2a fetch <BL-id> --to <dir>`),
		// not a `data` sub-verb — it resolves ANY blob-shaped attachment,
		// not only a contract-pinned `DP-` package (that is `a2a data
		// fetch`, unchanged by this wave).
		return cli.NewFetchCommand(nil), true
	case "data":
		// Nil operations: the catalog/help path only reads Name()+Synopsis()
		// (DataCommand.Run tolerates nil ops for every sub-verb it never
		// reaches here). catalogCommandRows expands "data" into per-sub rows
		// before it gets here; this stays for the callers that ask for the
		// verb itself.
		return cli.NewDataCommand(nil), true
	case "doctor":
		return cli.NewDoctorCommand(nil, "", "", "", ""), true
	case "update":
		return cli.NewUpdateCommand("", "", "", ""), true
	case "submit":
		return cli.NewSubmitCommand(nil, nil, nil, "", "", "", "", cli.SubmitHostConfig{}), true
	case "feedback":
		return cli.NewFeedbackCommand(nil, nil, "", "", nil), true
	case "await":
		return cli.NewAwaitCommand(nil), true
	case "whatsnew":
		return cli.NewWhatsnewCommand("", false), true
	case "adapt":
		// Metadata-only zero value: Name/Synopsis touch neither the binary
		// version nor the project config.
		return cli.NewAdaptCommand("", ""), true
	case "docs":
		// The real constructor, not a zero value: NewDocsCommand takes no
		// arguments at all, because the verb's only input is the embedded
		// tree. There is nothing to withhold from a metadata-only build.
		return cli.NewDocsCommand(), true
	case "work":
		// Metadata-only zero value: Name/Synopsis do not touch dependencies.
		return &cli.WorkCommand{}, true
	case "serve":
		return cli.NewServeCommand(nil), true
	}
	if construct, ok := readVerbs()[name]; ok {
		return construct(nil), true
	}
	if construct, ok := lifecycleVerbs()[name]; ok {
		return construct(lifecycleDeps{}), true
	}
	return nil, false
}

// catalogMCPRow is one "## MCP tools" section row.
type catalogMCPRow struct {
	Name        string
	Description string
}

// catalogMCPRows builds every "## MCP tools" row from the SAME
// mcp.BuildRegistry nil/stub-dep pattern cmd/a2a/mcp_parity_test.go's
// emptyRegistry() already uses (no handler in the returned registry is
// ever invoked here). Registry.List() already returns tools sorted by
// name.
func catalogMCPRows() []catalogMCPRow {
	reg := mcp.BuildRegistry(nil, mcp.WriteDeps{}, "", nil, mcp.NewDeps{})
	specs := reg.List()
	rows := make([]catalogMCPRow, 0, len(specs))
	for _, s := range specs {
		rows = append(rows, catalogMCPRow{Name: s.Name, Description: s.Description})
	}
	return rows
}

// catalogSurfaces is `--surfaces --json`'s per-surface JSON key universe
// (spec 13, agent-exchange-2026-08, §3.1): the CLI's `--json` read verbs
// plus the MCP read tool's own item shape, each derived by
// internal/skillcoverage.SurfaceKeys over the SAME type the surface
// actually marshals — never a second, hand-maintained field list. §3.1's
// own evidence for why this must be reflection, not an observed run: the
// six derived-state fields are `omitempty`/`omitzero` and populate only
// from the event that produced the state, so the one binary-tier fixture
// that reads inbox emits an empty array (internal/e2e/testdata/t3/
// inbox_outbox.txtar:7) — a fixture-derived universe would be green and
// blind, the exact defect this phase exists to remove.
//
// "at minimum" (§3.1's own words) is the operative constraint: the map
// literal below is not every JSON-emitting verb in the binary, only the
// five the spec names.
//
// THE RESIDUAL HOLE THIS USED TO STATE IS CLOSED, and how it was closed is
// the point: reflection over a LISTED set of types cannot see a newly
// added SURFACE, so a new command serializing a new type shipped with no
// ledger row and this flag said nothing about it — which is precisely what
// happened to internal/cli's ContractVerifyPublishedResult (P7), a new
// result type landing straight into the hole the comment here described.
// A confessed hole is not a guard. So the universe is no longer this
// literal alone: skillcoverage.WithRegistered folds in every surface that
// enrolled itself where its --json arm is defined — internal/cli's
// RegisterRenderSurfaces is the first, and the call below is what triggers
// it. A surface added that way needs no edit here at all. The registration
// is lazy and idempotent rather than an `init`, because `.golangci.project.yml`
// bans init functions and the ban is right; the cost of that is exactly the
// one visible call, at the DI root, where ordering is a fact rather than an
// import-graph accident.
//
// What is still a two-file change is the LEDGER ROW, deliberately: a new
// surface — registered or listed — must also appear in
// schemas/prose-coverage.yaml's own `surfaces:` declaration, and the gate
// that reads both reds when they disagree in EITHER direction. That is the
// half that makes a capability shipping with no prose visible, and it is
// meant to cost a human a line.
//
// mcp-item reflects cache.Item directly rather than internal/mcp's own
// wire wrapper (`{"items": [...], "skipped": [...]}`, tools_read.go's
// unexported itemsWithSkipped) — a2a_inbox/a2a_outbox wrap the IDENTICAL
// cache.Item this function already reflects for cli-inbox/cli-outbox.
// internal/mcp is outside this wave's edit allowlist and itemsWithSkipped
// is unexported, so this package cannot reach that exact type; hand-typing
// a second copy of its two-field shape here would be precisely the
// second, hand-maintained list this whole mechanism exists to avoid — for
// the item's OWN fields, which is where every P13 finding actually lives.
// Only the wrapper's two outer keys ("items", "skipped") are therefore not
// derived here; neither carries prose-relevant per-field content of its
// own (skipped is cache.SkippedFile's {path, reason} advisory, not
// exchange state).
func catalogSurfaces() map[string][]string {
	cli.RegisterRenderSurfaces()
	return skillcoverage.WithRegistered(map[string][]string{
		"cli-inbox":  skillcoverage.SurfaceKeys(reflect.TypeOf(cache.Item{})),
		"cli-outbox": skillcoverage.SurfaceKeys(reflect.TypeOf(cache.Item{})),
		"cli-thread": skillcoverage.SurfaceKeys(reflect.TypeOf(cache.ThreadResult{})),
		"cli-show":   skillcoverage.SurfaceKeys(reflect.TypeOf(cache.ShowResult{})),
		"mcp-item":   skillcoverage.SurfaceKeys(reflect.TypeOf(cache.Item{})),
	})
}

// catalogVocabulary is the DI-root union of the independently owned domain
// vocabularies. Embedding preserves fold.Vocabulary's established four JSON
// fields and values exactly; the additive families remain typed by their
// owners. Gate is derived from fold's HumanGates values rather than becoming a
// second gate registry.
type catalogVocabulary struct {
	fold.Vocabulary
	Reason              []cache.ReasonCode                `json:"reason"`
	RuleIdentity        []pendency.RuleIdentity           `json:"rule_identity"`
	Gate                []string                          `json:"gate"`
	Freshness           []operational.Freshness           `json:"freshness"`
	SourceFreshness     []operational.SourceFreshness     `json:"source_freshness"`
	WorkMode            []workreport.Mode                 `json:"work_mode"`
	DependencyDrift     []string                          `json:"dependency_drift"`
	ConsistencySeverity []operational.ConsistencySeverity `json:"consistency_severity"`
	OperationalState    []string                          `json:"operational_state"`
	LiveTransport       []string                          `json:"live_transport"`
}

func buildCatalogVocabulary() catalogVocabulary {
	base := fold.BuildVocabulary()
	gates := []string{}
	seen := make(map[string]bool, len(base.HumanGates))
	for _, gate := range base.HumanGates {
		if gate == "" || seen[gate] {
			continue
		}
		seen[gate] = true
		gates = append(gates, gate)
	}
	sort.Strings(gates)
	return catalogVocabulary{
		Vocabulary:          base,
		Reason:              cache.ReasonCodes(),
		RuleIdentity:        pendency.RuleIdentities(),
		Gate:                gates,
		Freshness:           operational.FreshnessValues(),
		SourceFreshness:     operational.SourceFreshnessValues(),
		WorkMode:            workreport.Modes(),
		DependencyDrift:     cache.DependencyDrifts(),
		ConsistencySeverity: operational.ConsistencySeverities(),
		OperationalState:    cache.OperationalStates(),
		LiveTransport:       html.LiveTransportStates(),
	}
}

// renderCatalog renders the full deterministic markdown document: a
// title/preamble, "## Commands" (sorted by name), "## MCP tools" (sorted
// by name). No timestamp, no absolute path, no version/sha — every line is
// either a literal string or read from a name-sorted, in-process
// construction, so two calls in the same build always produce identical
// bytes (spec 13 §8 AC #3 / T5's byte-diff drift gate).
func renderCatalog() string {
	var b strings.Builder
	b.WriteString("# a2a command / MCP tool catalog\n\n")
	b.WriteString("Generated by `a2a __catalog` (spec 13 §11 wave-7 amendment). Do not hand-edit — this file is regenerated from the built binary and byte-diffed by the `skill-drift` CI job (spec 13 T4/T5).\n\n")

	b.WriteString("## Commands\n\n")
	for _, r := range catalogCommandRows() {
		fmt.Fprintf(&b, "- `%s` — %s\n", r.Name, r.Synopsis)
	}
	b.WriteString("\n")

	b.WriteString("## MCP tools\n\n")
	for _, r := range catalogMCPRows() {
		fmt.Fprintf(&b, "- `%s` — %s\n", r.Name, r.Description)
	}

	return b.String()
}

// runCatalog implements the hidden `a2a __catalog` verb: prints the
// deterministic markdown catalog to stdout and exits 0. It is registered
// in wire.go's buildCommands() but deliberately absent from main.go's
// printUsage — it is a machine-consumed, not a user-facing, verb.
//
// `--vocabulary --json` switches it to the machine-readable vocabulary a
// GATE reads: every outcome, every state per kind, every transition name,
// every human gate, and the cache-owned reason and pendency-owned rule
// identity families. Each comes from its domain enumerator rather than a list
// at this composition point. Without it, a gate policing what a component may
// spell has to carry its own copy of the list — correct the day it is written
// and silently wrong the day a value is added, which is the defect this epic
// exists to remove.
//
// `--surfaces --json` (spec 13, agent-exchange-2026-08, §3.1) switches it
// to catalogSurfaces()'s per-surface JSON key universe — see that
// function's own doc comment for what it derives, why reflection rather
// than an observed run, and the residual hole (a newly added SURFACE is
// not caught; only a newly added FIELD on an already-listed one is).
//
// `--sensitive-shapes --json` (space-notify-2026-08 P1 §"the surface P7
// needs") switches it to internal/sensitive.ContentMatchers() — the closed
// credential-shape matcher list, as data. It exists so a gate (P7's
// check-notify-secrets.sh) can ASK the binary for the set it polices rather
// than inlining a second copy of the regex — the same discipline
// --vocabulary already applies for the fold/cache/pendency/operational
// vocabularies.
//
// The bare `a2a __catalog` output is UNCHANGED, byte for byte:
// skill/a2ahub/reference/commands.md is its committed projection and the
// skill-drift job regenerates and diffs it.
func runCatalog(args []string, stdout, stderr io.Writer) int {
	vocabulary, surfaces, sensitiveShapes, asJSON := false, false, false, false
	for _, arg := range args {
		switch arg {
		case "--vocabulary":
			vocabulary = true
		case "--surfaces":
			surfaces = true
		case "--sensitive-shapes":
			sensitiveShapes = true
		case "--json":
			asJSON = true
		default:
			_, _ = fmt.Fprintf(stderr, "a2a __catalog: unknown flag %q (accepts --vocabulary --surfaces --sensitive-shapes --json)\n", arg)
			return 2
		}
	}
	projections := 0
	for _, on := range []bool{vocabulary, surfaces, sensitiveShapes} {
		if on {
			projections++
		}
	}

	switch {
	case projections > 1:
		// Refused rather than picking one silently: each is a different
		// projection of a different question ("what may a component
		// spell" vs. "what does a read surface emit" vs. "what credential
		// shape does the closed matcher list police"), and a caller asking
		// for more than one at once has a bug worth surfacing, not a
		// default worth guessing.
		_, _ = fmt.Fprintln(stderr, "a2a __catalog: --vocabulary, --surfaces, and --sensitive-shapes are different projections — pass one")
		return 2
	case vocabulary && !asJSON:
		// Refused rather than defaulted to markdown. The vocabulary exists
		// to be PARSED; rendering it would invite a gate to read prose,
		// which is how the forbidden list becomes hand-maintained again by
		// a different route.
		_, _ = fmt.Fprintln(stderr, "a2a __catalog: --vocabulary requires --json (the vocabulary exists to be parsed, never rendered)")
		return 2
	case surfaces && !asJSON:
		_, _ = fmt.Fprintln(stderr, "a2a __catalog: --surfaces requires --json (the surface catalogue exists to be parsed, never rendered)")
		return 2
	case sensitiveShapes && !asJSON:
		_, _ = fmt.Fprintln(stderr, "a2a __catalog: --sensitive-shapes requires --json (the sensitive-shape set exists to be parsed, never rendered)")
		return 2
	case asJSON && !vocabulary && !surfaces && !sensitiveShapes:
		_, _ = fmt.Fprintln(stderr, "a2a __catalog: --json is only defined with --vocabulary, --surfaces, or --sensitive-shapes (the command catalog itself is markdown by contract)")
		return 2
	case vocabulary:
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(buildCatalogVocabulary()); err != nil {
			_, _ = fmt.Fprintf(stderr, "a2a __catalog: encode vocabulary: %v\n", err)
			return 1
		}
		return 0
	case surfaces:
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(catalogSurfaces()); err != nil {
			_, _ = fmt.Fprintf(stderr, "a2a __catalog: encode surfaces: %v\n", err)
			return 1
		}
		return 0
	case sensitiveShapes:
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(sensitive.ContentMatchers()); err != nil {
			_, _ = fmt.Fprintf(stderr, "a2a __catalog: encode sensitive-shapes: %v\n", err)
			return 1
		}
		return 0
	}

	_, _ = io.WriteString(stdout, renderCatalog())
	return 0
}
