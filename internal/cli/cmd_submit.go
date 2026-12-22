// OP-204 `a2a validate`, OP-205 `a2a submit`, OP-220 `a2a submit --batch`/
// `--drafts` (spec 06 T1/T1.1/T1.2). This file's only package-level
// symbols are ValidateCommand/SubmitCommand + their NewXCommand
// constructors, the submitFunnel seam interface, the submitFirstTransition
// table, and file-private, uniquely-named helpers (submit* prefix) — no
// shared helper, no package var beyond that lookup table, per this
// phase's plan Placement decision (avoids collision with P7/P8/P9's
// parallel verb files in this package).
package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ydnikolaev/a2ahub/internal/artifact"
	"github.com/ydnikolaev/a2ahub/internal/fold"
	"github.com/ydnikolaev/a2ahub/internal/host"
	"github.com/ydnikolaev/a2ahub/internal/space"
	"github.com/ydnikolaev/a2ahub/internal/template"
	"github.com/ydnikolaev/a2ahub/internal/validate"
	"gopkg.in/yaml.v3"
)

// submitFirstTransition maps an envelope type to the §3.4 entry
// transition `a2a submit` emits (T1.1, quoted: "submit for exchanges,
// publish for standing/broadcast types, propose for decisions") —
// cross-checked against internal/fold/table.go's own draft-fromState rows
// for each kind, not re-derived from prose. Table-driven, no per-type
// branch (Future-proofing table, §9).
var submitFirstTransition = map[string]string{
	"contract":     fold.TPublish,
	"requirement":  fold.TPublish,
	"question":     fold.TSubmit,
	"work_request": fold.TSubmit,
	"decision":     fold.TPropose,
	"handoff":      fold.TSubmit,
	"response":     fold.TSubmit,
	"announcement": fold.TPublish,
}

// submitFoldKind maps the same envelope discriminator to fold's domain kind.
// Keeping this beside submitFirstTransition makes the fresh-candidate inputs
// explicit; the evaluator, not this table, remains the owner of outcomes.
var submitFoldKind = map[string]fold.Kind{
	"contract":     fold.KindContract,
	"requirement":  fold.KindRequirement,
	"question":     fold.KindQuestion,
	"work_request": fold.KindWorkRequest,
	"decision":     fold.KindDecision,
	"handoff":      fold.KindHandoff,
	"response":     fold.KindResponse,
	"announcement": fold.KindAnnouncement,
}

// --- validate (OP-204) ---------------------------------------------------

// validateReport is one path's JSON report line — `a2a validate`'s
// machine-readable output shape (§7.2 OP-204: "V1/V2 checks, machine-
// readable (JSON) output"). This phase's `validate` verb runs V1
// (ValidateDraft) only — a standalone V2 preview would need a synthetic
// candidate event/LocalContext this verb has no legitimate way to
// construct outside of `submit`'s own flow; see this phase's Deviations
// report.
type validateReport struct {
	Path   string           `json:"path"`
	Result *validate.Result `json:"result,omitempty"`
	Error  string           `json:"error,omitempty"`
}

// ValidateCommand implements `a2a validate [path|--all]`: delegates to
// internal/validate (P3) for V1 (schema-class) checks; this phase adds no
// validation logic, only wires the CLI verb (§0.5 domain table).
type ValidateCommand struct {
	engine     *validate.Engine
	stagingDir string

	// CIGitHubActor is the config-layer-injected GITHUB_ACTOR fallback for
	// `--ci` diff-authz (config & secrets rail: this package never reads
	// the environment itself — cmd/a2a resolves it and injects it). The
	// `--author` flag, when given, takes precedence over this.
	CIGitHubActor string

	// MirrorDir is the connected space checkout, injected by the wiring
	// layer the same way CIGitHubActor is — this package never resolves it
	// itself. EMPTY means "no space is known", and that is a real state
	// rather than an oversight: `a2a validate` runs against staging and may
	// be invoked with no space at all.
	//
	// It is read for exactly one question: whether a contract companion the
	// descriptor declares but this batch does not carry ALREADY EXISTS in
	// the space. Without it, `--all` cannot tell a missing companion from an
	// unchanged one, and space.ContractCarriedMembership's own contract says
	// nil means UNKNOWN — the REF-014 direction then does not fire, rather
	// than firing on a guess.
	MirrorDir string

	readFile func(path string) ([]byte, error)
	readDir  func(dir string) ([]os.DirEntry, error)
}

// NewValidateCommand constructs the validate command. engine must not be
// nil (rails anti-pattern #10). stagingDir is `.a2a/staging/`'s path,
// used by --all.
func NewValidateCommand(engine *validate.Engine, stagingDir string) *ValidateCommand {
	return &ValidateCommand{engine: engine, stagingDir: stagingDir, readFile: os.ReadFile, readDir: os.ReadDir}
}

// Name implements cli.Command.
func (c *ValidateCommand) Name() string { return "validate" }

// Synopsis implements cli.Command.
func (c *ValidateCommand) Synopsis() string {
	return "validate a draft (V1), JSON output: validate <path> | validate --all | validate --ci [--space <id>] (--ci needs a space manifest at cwd: from a participant project, run it inside the connected space's synced mirror, or name the space with --space)"
}

// Run implements cli.Command. Exit codes: 2 = usage; 1 = one or more
// paths invalid or unreadable; 0 = every checked path is V1-valid. JSON
// output is always written to stdout, even on a non-zero exit (rails:
// "JSON output modes stay machine-parseable on error").
func (c *ValidateCommand) Run(ctx context.Context, args []string, stdio IO) int {
	fs := flag.NewFlagSet("validate", flag.ContinueOnError)
	fs.SetOutput(stdio.Stderr)
	all := fs.Bool("all", false, "validate every staged draft under .a2a/staging/")
	ci := fs.Bool("ci", false, "CI mode: validate a space-repo checkout's changed/all artifacts (V2 + diff-authz)")
	mode := fs.String("mode", "", "CI mode scope: v3-pr | v3-full-repo")
	base := fs.String("base", "", "CI mode base sha for the v3-pr diff (git diff <base>...HEAD)")
	author := fs.String("author", "", "CI mode PR author github login for diff-authz (else GITHUB_ACTOR)")
	spaceID := fs.String("space", "", "CI mode: run against this connected space's synced mirror instead of the cwd")
	// Wave K fix (live run 6, "thirteen verbs refuse a flag written after
	// their positional argument"): parseArgsAnyOrder (cli.go), not a bare
	// fs.Parse(args) — `validate <path> --all` used to leave --all unset
	// (flag.Parse stops at the first non-flag token) and then refuse on
	// fs.NArg() != 1 with the SECOND, unconsumed "--all" token counted as
	// a positional.
	positional, err := parseArgsAnyOrder(fs, args)
	if err != nil {
		return 2
	}

	// The `--ci` path is additive and self-contained (spec 17 T1): it
	// runs against the CI checkout cwd (".") — never .a2a/staging/ — and
	// leaves the existing `validate <path>` / `--all` paths untouched.
	if *ci {
		actor := *author
		if actor == "" {
			actor = c.CIGitHubActor
		}
		// AC-2: `--space <id>` removes the `cd` entirely. The mirror list
		// comes from participantConnectedSpaceMirrors, which already resolves
		// the machine config best-effort — the same one the stateless refusal
		// below names — so naming a space needs no new wiring, only the flag.
		root := "."
		if *spaceID != "" {
			mirrors := participantConnectedSpaceMirrors(".")
			found := ""
			known := make([]string, 0, len(mirrors))
			for _, m := range mirrors {
				known = append(known, m.ID)
				if m.ID == *spaceID {
					found = m.MirrorDir
				}
			}
			if found == "" {
				// AC-3: an unknown id names the ids that ARE connected, so the
				// next step is satisfiable from where the caller stands rather
				// than being "check your spelling".
				connected := "no space is connected to this project"
				if len(known) > 0 {
					connected = "connected: " + strings.Join(known, ", ")
				}
				refusal, rerr := NewRefusal(
					fmt.Sprintf("validate --ci --space %s", *spaceID),
					fmt.Sprintf("%s is not a connected space of this project (%s)", *spaceID, connected),
					"run `a2a connect` to add it, or name one of the ids above",
				)
				if rerr != nil {
					// Unreachable: the next step above is a literal, and
					// NewRefusal refuses only an EMPTY one. Named as a bug
					// rather than re-printed with %v — the constructor has
					// exactly one failure cause and restating it tells the
					// reader nothing the sentence does not. Same shape
					// cmd_validate_ci.go:118 and cmd_adapt.go:397 already use.
					_, _ = fmt.Fprintln(stdio.Stderr, "validate: internal error building a refusal (empty next step) — this is a bug in cmd_submit.go, file one")
					return 2
				}
				_, _ = fmt.Fprintln(stdio.Stderr, refusal)
				return 2
			}
			root = found
		}
		return runValidateCI(ctx, c.engine, root, gitDiffNameOnly, *mode, *base, actor, stdio)
	}

	var paths []string
	var allCarried stagedCarriedSet
	if *all {
		entries, err := c.readDir(c.stagingDir)
		if err != nil && !os.IsNotExist(err) {
			_, _ = fmt.Fprintf(stdio.Stderr, "validate: cannot list %s: %v\n", c.stagingDir, err)
			return 1
		}
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
				paths = append(paths, filepath.Join(c.stagingDir, e.Name()))
			}
		}
		// P9 A-1 (spec 09, fb-20260820-d1e370): `--all` was a NON-recursive
		// readDir of the staging root filtered to top-level `*.md`, so it
		// returned green over a tree in which fifteen files were about to be
		// carried and judged none of them. A staged companion lives at
		// `.a2a/staging/<system>/provides/<slug>/artifacts/` and was
		// unreachable by construction — a verdict named "all" that covers
		// one directory level is a claim read in place of the thing it
		// stands for.
		//
		// The widening reuses SUBMIT'S OWN carry collector
		// (template.ContractSidecarsFromStaging), never a recursive `*.md`
		// walk: a recursive walk would re-create the incident one directory
		// over by judging the changelog as an artifact again (A-2), and it
		// would judge files `submit` does not carry. Because the two verbs
		// share one collector, they cannot answer differently about one
		// tree.
		carried, err := c.stagedCarriedSet(paths)
		if err != nil {
			_, _ = fmt.Fprintf(stdio.Stderr, "validate: %v\n", err)
			return 1
		}
		allCarried = carried
	} else {
		if len(positional) != 1 {
			_, _ = fmt.Fprintln(stdio.Stderr, "usage: a2a validate <path> | a2a validate --all")
			_, _ = fmt.Fprintln(stdio.Stderr, workflowLine("loop-send"))
			return 2
		}
		// A bare staged artifact id (no "/", no ".md" suffix — e.g. what
		// `a2a new` just printed) resolves to <staging>/<id>.md, exactly
		// like `a2a submit <id>` already does — resolveSubmitTarget below
		// is submit's own id-resolution, reused here rather than
		// reinvented, so the two verbs never drift on what a bare id means.
		paths = []string{resolveSubmitTarget(c.stagingDir, positional[0])}
	}

	var reports []validateReport
	allValid := true
	for _, p := range paths {
		raw, err := c.readFile(p)
		if err != nil {
			allValid = false
			reports = append(reports, validateReport{Path: p, Error: err.Error()})
			continue
		}
		// A consumes.yaml is not an artifact (no envelope, no id) but it IS
		// normative (§5.2.3 / D-022) and the space CI checks it — so the
		// authoring verb checks the same file the same way, rather than
		// reporting "missing frontmatter" on a file that has none by design.
		var result validate.Result
		if isConsumesRegistry(p) {
			result, err = c.engine.ValidateConsumes(raw)
		} else {
			result, err = c.engine.ValidateDraft(validate.Draft{Path: p, Raw: raw})
		}
		if err != nil {
			allValid = false
			reports = append(reports, validateReport{Path: p, Error: err.Error()})
			continue
		}
		if !result.Valid {
			allValid = false
		}
		reports = append(reports, validateReport{Path: p, Result: &result})
		if result.Valid && !isConsumesRegistry(p) {
			c.adviseUnfilledPlaceholders(p, raw, stdio.Stderr)
		}
	}

	// A-3/A-4: every carried path is judged by its CLASSIFICATION, and the
	// membership rules submit refuses on (S-3 undeclared, S-4
	// declared-but-absent) are reported here too, so `--all` is a true dry
	// run of submit's refusals rather than a weaker sibling of them.
	for _, rep := range allCarried.reports() {
		if rep.Result != nil && !rep.Result.Valid {
			allValid = false
		}
		reports = append(reports, rep)
	}

	enc := json.NewEncoder(stdio.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(reports); err != nil {
		_, _ = fmt.Fprintf(stdio.Stderr, "validate: cannot encode JSON output: %v\n", err)
		return 1
	}
	if !allValid {
		return 1
	}
	return 0
}

// adviseUnfilledPlaceholders prints one advisory line per template placeholder
// still present in a V1-valid draft, naming the path and the fix, to stderr.
//
// fb-20261123-96daf6: `a2a validate` said `valid: true` on a draft that
// `a2a submit` then refused with POL-010 once per field. POL-010 is V2-only by
// design (AC-401.1 keeps V1 clean on a placeholder-only draft), so the verdict
// itself cannot change; this is a preview of the refusal, never a verdict. It
// writes to stderr and nowhere else: the JSON on stdout, `valid`, and the exit
// code are exactly what they were. The hits come from the same walk submit
// runs (validate.UnfilledPlaceholders), so the preview and the refusal cannot
// disagree.
func (c *ValidateCommand) adviseUnfilledPlaceholders(path string, raw []byte, w io.Writer) {
	hits, err := validate.UnfilledPlaceholders(raw)
	if err != nil {
		// Could not look is not the same as nothing found: say so, still
		// without failing the verb (V1 already parsed this draft, so this is
		// a defensive branch rather than an expected one).
		_, _ = fmt.Fprintf(w, "advisory: %s: could not check for unfilled template placeholders: %v\n", path, err)
		return
	}
	for _, v := range hits {
		_, _ = fmt.Fprintf(w, "advisory: %s: %s — `a2a submit` will refuse this draft with %s\n", path, v.Message, v.Code)
	}
}

// stagedCarriedSet is `validate --all`'s widened half: exactly the files
// `a2a submit` would carry for the staged contract drafts it was already
// listing, plus each contract's descriptor so the inventory can be read.
//
// It keeps BOTH spellings of every path on purpose. `files` holds the
// SPACE-relative form — the only form the descriptor's `artifacts:`
// inventory and space.ContractCarriedMembership speak. `localOf` maps that
// back to the staging path an author can actually open, which is the form
// every other line of this report already uses.
type stagedCarriedSet struct {
	files   []space.FileWrite
	localOf map[string]string
	// mirrorDir carries ValidateCommand.MirrorDir through to the membership
	// call; empty means the space is unknown. See that field's own comment.
	mirrorDir string
}

// stagedCarriedSet.reports renders one validateReport per judged path, in a
// deterministic order, carrying whatever membership violations name it.
//
// A-5: the report SHAPE is unchanged — one validateReport per path. Only
// the number of lines grows (12 -> 27 in the incident). The existing t3
// assertions (new_validate.txtar, digest_possession.txtar) assert
// `"valid": true` and specific codes, never a count of report lines.
func (s stagedCarriedSet) reports() []validateReport {
	if len(s.files) == 0 {
		return nil
	}
	byPath := map[string][]validate.Violation{}
	for _, v := range carriedFindingViolations(space.ContractCarriedMembership(s.files, space.PresenceFromDir(s.mirrorDir))) {
		byPath[v.Path] = append(byPath[v.Path], v)
	}

	classes := map[string]space.Carried{}
	for _, carried := range space.ClassifyCarriedBatch(s.files) {
		classes[carried.Path] = carried
	}

	seen := map[string]bool{}
	var out []validateReport
	emit := func(spacePath string) {
		if seen[spacePath] {
			return
		}
		seen[spacePath] = true
		violations := byPath[spacePath]
		if violations == nil {
			violations = []validate.Violation{}
		}
		out = append(out, validateReport{
			Path: s.local(spacePath),
			Result: &validate.Result{
				Valid:           len(violations) == 0,
				InvocationPoint: validate.V1,
				ArtifactID:      classes[spacePath].ContractID,
				Violations:      violations,
			},
		})
	}
	for _, f := range s.files {
		// The descriptor itself already has its own report line, produced
		// from the TOP-LEVEL staged draft this collector was seeded from —
		// emitting it twice would be two verdicts about one file.
		if classes[f.Path].Class == space.CarriedArtifact {
			continue
		}
		emit(f.Path)
	}
	// S-4's own paths are, by definition, not in `files`: the inventory
	// names a file nothing carries. Reported under the staging path the
	// entry points at, so the message and the line agree about where to
	// put the missing file.
	missing := make([]string, 0, len(byPath))
	for p := range byPath {
		if !seen[p] {
			missing = append(missing, p)
		}
	}
	sort.Strings(missing)
	for _, p := range missing {
		emit(p)
	}
	return out
}

// local maps a space-relative carried path back to the staging path it was
// read from (or would be read from).
func (s stagedCarriedSet) local(spacePath string) string {
	if local, ok := s.localOf[spacePath]; ok {
		return local
	}
	return filepath.Join(s.stagingRoot(), filepath.FromSlash(spacePath))
}

// stagingRoot recovers the staging directory from any known mapping, so a
// path the collector never saw (S-4's missing entry) still renders in the
// same form as its siblings.
func (s stagedCarriedSet) stagingRoot() string {
	for spacePath, local := range s.localOf {
		return strings.TrimSuffix(local, string(filepath.Separator)+filepath.FromSlash(spacePath))
	}
	return ""
}

// stagedCarriedSet collects, for every staged CONTRACT draft among paths,
// exactly what `a2a submit` would carry for it — through submit's own
// collector, never a second walker (internal/mcp/tools_submit.go:237's own
// comment already forbids a second one).
//
// A draft that is not a contract, or whose id is not parseable, contributes
// nothing: `--all`'s existing per-path report already says whatever there
// is to say about it, and a widening that started reporting NEW errors for
// a malformed draft would be reporting the same defect twice.
func (c *ValidateCommand) stagedCarriedSet(paths []string) (stagedCarriedSet, error) {
	out := stagedCarriedSet{localOf: map[string]string{}, mirrorDir: c.MirrorDir}
	for _, p := range paths {
		raw, err := c.readFile(p)
		if err != nil {
			continue
		}
		fm, err := artifact.ParseFrontmatter(raw)
		if err != nil {
			continue
		}
		var probe struct {
			ID   string `yaml:"id"`
			Type string `yaml:"type"`
		}
		if err := yaml.Unmarshal(fm.YAML, &probe); err != nil {
			continue
		}
		if probe.Type != "contract" {
			continue
		}
		parsed, err := artifact.ParseID(probe.ID)
		if err != nil {
			continue
		}
		layout, err := space.NewLayout(parsed.System)
		if err != nil {
			continue
		}
		// The descriptor joins the batch at its SPACE-relative path so the
		// inventory can be read from the same bytes submit would carry —
		// but it keeps the top-level staging path it was actually read
		// from, which is the one an author edits.
		descriptorPath := layout.ProvidesContract(parsed.Slug)
		out.files = append(out.files, space.FileWrite{Path: descriptorPath, Content: raw})
		out.localOf[descriptorPath] = p

		sidecars, err := template.ContractSidecarsFromStaging(c.stagingDir, parsed.System, parsed.Slug)
		if err != nil {
			return stagedCarriedSet{}, fmt.Errorf("cannot collect carried files for %s: %w", probe.ID, err)
		}
		for _, sc := range sidecars {
			out.files = append(out.files, sc)
			out.localOf[sc.Path] = filepath.Join(c.stagingDir, filepath.FromSlash(sc.Path))
		}
	}
	return out, nil
}

var _ Command = (*ValidateCommand)(nil)

// --- submit (OP-205, OP-220) ----------------------------------------------

// submitFunnel is this file's own narrow consumer-side seam over
// *space.WriteFunnel (rails ISP/DI) — *space.WriteFunnel satisfies it
// structurally; tests inject a hand-written fake so submit is unit-
// testable without a live git remote or GitHub call.
type submitFunnel interface {
	Submit(ctx context.Context, req space.SubmitRequest) (space.WriteResult, error)
}

// submitEventActor is the event/v1 actor shape (kind/name/system —
// distinct from the base envelope actor block, which has no `system`).
type submitEventActor struct {
	Kind   string `yaml:"kind"`
	Name   string `yaml:"name"`
	System string `yaml:"system"` // Model and Session are DETECTED (schemas/fill-classes.yaml) and were
	// structurally unreachable from this writer until P3: both event schemas
	// allow them, internal/validate's POL-016 bound-checks them, and no
	// first-party writer could produce either — so the policy was dead code
	// against everything that actually writes events.
	Model   string `yaml:"model,omitempty"`
	Session string `yaml:"session,omitempty"`
}

// submitEventDoc is this file's own minimal event/v1 document builder —
// just the fields §5.2.2/event.schema.json requires for a fresh entry
// transition (schema, event, space, subject, transition, actor, at).
type submitEventDoc struct {
	Schema     string           `yaml:"schema"`
	Event      string           `yaml:"event"`
	Space      string           `yaml:"space"`
	Subject    string           `yaml:"subject"`
	Transition string           `yaml:"transition"`
	State      string           `yaml:"state,omitempty"`
	Actor      submitEventActor `yaml:"actor"`
	At         string           `yaml:"at"`
}

// errMissingHostBaseBranch is returned when a command built over this
// package's HostConfig-shaped seam (SubmitCommand, LifecycleCommand's own
// lifecycleDeps, SpaceCommand) reaches its own SubmitRequest-building step
// with BaseBranch empty (no-silent-yes-2026-08 Group A). cmd/a2a/wire.go's
// resolveLifecycleDepsWithPolicy resolves this field via
// space.ResolveBaseBranch (REF-026, schemas/errors/v1/registry.yaml) before
// constructing any of these commands, so an empty field this deep is a
// wiring bug — not something a caller here may guess past. Wave 5b already
// deleted the equivalent "main" fallback one layer down, in
// internal/space's own write funnel (funnel.go's resolvedBaseBranch); this
// closes the same silent-yes shape at every internal/cli caller that had
// reintroduced it above the funnel.
var errMissingHostBaseBranch = errors.New("cli: HostCfg.BaseBranch is empty; resolve it via space.ResolveBaseBranch before wiring this command")

// SubmitHostConfig carries the write funnel's per-space host-facing
// config a SubmitRequest needs beyond the artifact content itself (§4.2
// D-002): the push/PR target and commit authorship. cmd/a2a resolves
// RemoteURL from the connected space's Ref.RepoURL, Credential via
// space.ResolveCredential (§7.4/§10.5), and Repo from the space's known
// GitHub owner/name, before constructing the submit command with this.
type SubmitHostConfig struct {
	// RemoteURL is the push target (`git push` destination); Repo is the
	// same space identified for the OpenPR/FindPRByHeadBranch host calls
	// (host.Repo's owner/name shape — distinct from RemoteURL).
	RemoteURL string
	Repo      host.Repo
	// BaseBranch is the PR's target branch — resolved by the caller
	// (cmd/a2a/wire.go's resolveLifecycleDepsWithPolicy, via
	// space.ResolveBaseBranch) from the connected space's own mirror
	// BEFORE constructing a command with this config. A zero value here is
	// a wiring bug, not something Run guesses past: no-silent-yes-2026-08's
	// Group A deleted the "main" fallback SubmitCommand.buildRequest used
	// to substitute for it — the same defect wave 5b already deleted one
	// layer down, in space's own write funnel (see funnel.go's
	// resolvedBaseBranch). buildRequest refuses (errMissingHostBaseBranch)
	// rather than push at a branch nobody named.
	BaseBranch string
	Credential host.Credential
	// CommitAuthorName/Email are the system's machine account (T1.1,
	// quoted: "Commit author = the system's machine account").
	CommitAuthorName  string
	CommitAuthorEmail string
}

// SubmitCommand implements `a2a submit <artifact>` / `a2a submit --batch
// <artifact...>` / `a2a submit --drafts` (§7.2 OP-205/OP-220, T1.1/T1.2
// quoted). Foreign-section refusal (AC-201.3) and the idempotent
// already-submitted check (AC-301.1) both run locally, BEFORE the write
// funnel is ever called — the funnel's own step 0 (FindPRByHeadBranch) is
// itself a host call, so relying on it to catch either would violate the
// "before any git/network call" requirement.
type SubmitCommand struct {
	funnel     submitFunnel
	legality   *LegalityAdapter
	pending    PendingMarker
	mirrorDir  string
	spaceID    string
	ownSystem  string
	stagingDir string
	hostCfg    SubmitHostConfig

	now      func() time.Time
	entropy  io.Reader
	readFile func(path string) ([]byte, error)
	// writeFile writes the guidance-stripped draft back to its staging path
	// (loadItems), so the bytes that were validated are the bytes that land.
	writeFile func(path string, data []byte, perm os.FileMode) error
}

// NewSubmitCommand constructs the submit command. funnel, legality and
// pending must not be nil (rails anti-pattern #10 — inject
// NewNoopPendingMarker() until P7 lands). mirrorDir is the connected
// space's local mirror clone working directory; spaceID identifies that
// space for the PendingMarker seam; ownSystem is this project's
// configured own system id (§7.4); stagingDir is `.a2a/staging/`'s path;
// hostCfg supplies the push/PR target and commit authorship a real
// submit needs (see SubmitHostConfig's own doc comment).
func NewSubmitCommand(funnel submitFunnel, legality *LegalityAdapter, pending PendingMarker, mirrorDir, spaceID, ownSystem, stagingDir string, hostCfg SubmitHostConfig) *SubmitCommand {
	return &SubmitCommand{
		funnel: funnel, legality: legality, pending: pending,
		mirrorDir: mirrorDir, spaceID: spaceID, ownSystem: ownSystem, stagingDir: stagingDir,
		hostCfg: hostCfg,
		now:     time.Now, entropy: rand.Reader, readFile: os.ReadFile, writeFile: atomicWriteFile,
	}
}

// Name implements cli.Command.
func (c *SubmitCommand) Name() string { return "submit" }

// Synopsis implements cli.Command.
func (c *SubmitCommand) Synopsis() string {
	return "validate (V2) and submit staged draft(s): submit <artifact> | submit --batch <artifact...> | submit --drafts"
}

type submitItem struct {
	path string
	raw  []byte
	env  submitEnvelopeProbe
}

// Run implements cli.Command. Exit codes: 2 = usage; 1 = refusal,
// validation failure, or a funnel/IO error; 0 = success (including the
// idempotent already-submitted no-op, whether whole or per-artifact).
func (c *SubmitCommand) Run(ctx context.Context, args []string, stdio IO) int {
	// The clock starts before the arguments are read: a write that is slow
	// before it reaches the funnel is as slow as one that is slow inside it.
	// Whether to print is known only once the arguments are parsed, so the
	// report reads it when the run ends.
	clock := newPhaseClock("a2a submit", "write")
	var timing bool
	defer clock.hold(&stdio, &timing)()
	targets, timing, err := resolveSubmitArgs(c.stagingDir, args)
	clock.Mark("args")
	if err != nil {
		var ue *SubmitUsageError
		if errors.As(err, &ue) {
			_, _ = fmt.Fprintln(stdio.Stderr, ue.Error())
			return 2
		}
		_, _ = fmt.Fprintf(stdio.Stderr, "submit: %v\n", err)
		return 1
	}
	if len(targets) == 0 {
		_, _ = fmt.Fprintln(stdio.Stdout, "submit: nothing to submit")
		return 0
	}

	items, err := c.loadItems(targets)
	clock.Mark("load")
	if err != nil {
		_, _ = fmt.Fprintf(stdio.Stderr, "submit: %v\n", err)
		return 1
	}

	// A draft whose `space:` is still the unfilled `<space-id>` template
	// placeholder (schemas/templates/v1/*.md) is a draft that was never
	// finished, not a resolvable-but-wrong space id — catch it here, before
	// any git/network call, so the user sees "the draft was never filled
	// in" rather than the wire layer's own "not a connected space" message
	// quoting the placeholder back as if it were a real value.
	for _, it := range items {
		if submitIsPlaceholder(it.env.Space) {
			_, _ = fmt.Fprintf(stdio.Stderr, "submit: %s: draft's space was never filled in (re-run `a2a new`, or pass `--field space=<space-id>`)\n", it.path)
			return 1
		}
	}

	// AC-201.3: foreign-section refusal, BEFORE any git/network call,
	// all-or-nothing across the whole batch.
	for _, it := range items {
		if it.env.From != c.ownSystem && !slices.Contains(c.legality.OwnPreviousIDs(), it.env.From) {
			_, _ = fmt.Fprintf(stdio.Stderr, "submit: %s: refused (CC-002 foreign-section): artifact `from` %q does not match configured own system %q\n", it.path, it.env.From, c.ownSystem)
			return 1
		}
	}

	// One commit -> one PR -> one repo (D-002/OP-220): every item in a
	// batch MUST target the same space, else the funnel would stamp a
	// falsified `space` on artifacts belonging elsewhere. Guard before any
	// git/network work.
	for _, it := range items {
		if it.env.Space != items[0].env.Space {
			_, _ = fmt.Fprintf(stdio.Stderr, "submit: refused: batch spans multiple spaces (%q vs %q) — one submit is one space\n", items[0].env.Space, it.env.Space)
			return 1
		}
	}

	// AC-301.1: per-artifact idempotency — an already-submitted subject is
	// excluded from the new commit, never re-validated or re-committed.
	fresh, alreadyDone, err := c.partitionByHistory(items)
	clock.Mark("history")
	if err != nil {
		_, _ = fmt.Fprintf(stdio.Stderr, "submit: %v\n", err)
		return 1
	}
	for _, id := range alreadyDone {
		_, _ = fmt.Fprintf(stdio.Stdout, "submit: %s: already submitted\n", id)
	}
	if len(fresh) == 0 {
		return 0
	}

	req, ids, carried, err := c.buildRequest(fresh)
	clock.Mark("build-request")
	if err != nil {
		_, _ = fmt.Fprintf(stdio.Stderr, "submit: %v\n", err)
		return 1
	}

	// P9 S-1/S-3/S-4/S-5/S-6 (spec 09, fb-20260820-d1e370): `a2a submit`
	// promises "validate + open a PR" and carried fifteen sidecars it never
	// judged — the space's own `--ci` was the first thing to look at them,
	// and it refused one, so the PR was dead on arrival and the author's
	// only signal was a CI annotation on a file no local verb had mentioned.
	//
	// Every carried path is classified against the descriptor's own
	// inventory, carried in the SAME commit, in BOTH directions: a carried
	// file nothing declares is refused (POL-013), and a declared entry
	// nothing carries is refused (REF-014) — the failure
	// internal/template/contract_scaffold.go:197 already warns about in a
	// comment. This joins the existing pre-flight refusal loop above rather
	// than inventing a second refusal stage, so it is all-or-nothing across
	// the batch and lands BEFORE any git or network call: the funnel below
	// is never reached.
	if violations := carriedFindingViolations(space.ContractCarriedMembership(req.Files, space.PresenceFromDir(c.mirrorDir))); len(violations) > 0 {
		printCarriedClassification(stdio.Stderr, req.Files)
		for _, v := range violations {
			_, _ = fmt.Fprintf(stdio.Stderr, "submit: refused [%s] %s: %s\n", v.Code, v.Path, v.Message)
		}
		return 1
	}

	clock.Mark("carried-check")
	req.Phases = clock
	result, err := c.funnel.Submit(ctx, req)
	if err != nil {
		_, _ = fmt.Fprintf(stdio.Stderr, "submit: %v\n", err)
		return 1
	}

	switch result.State {
	case space.WriteStateAlreadyOpen, space.WriteStateAlreadyMerged:
		_, _ = fmt.Fprintf(stdio.Stdout, "submit: already submitted (PR %s, %s)\n", result.PRURL, result.State)
		return 0
	case space.WriteStateMerged:
		// THIS call opened the PR and landed it (P45 M4): GitHub declined to
		// arm auto-merge because the PR was already mergeable, the required
		// check was explicitly green, so the funnel merged it. Deliberately
		// NOT the "already submitted" branch — that sentence would be a lie
		// about a first-time write — and deliberately not the default branch
		// either: MarkPending would record a pending-merge marker for a write
		// that has nothing left to wait for.
		_, _ = fmt.Fprintf(stdio.Stdout, "submit: opened PR %s for %s and merged it — the artifact is on the space's base branch now\n",
			result.PRURL, strings.Join(ids, ", "))
		return 0
	default:
		// One marker per artifact: a marker is a file named by its artifact id,
		// and req.ArtifactID of a batch is the joined composite.
		for _, id := range ids {
			if err := c.pending.MarkPending(ctx, c.spaceID, id, result); err != nil {
				_, _ = fmt.Fprintf(stdio.Stderr, "submit: pending-merge marker failed: %v\n", err)
				return 1
			}
		}
		_, _ = fmt.Fprintf(stdio.Stdout, "submit: opened PR %s for %s (%s)\n", result.PRURL, strings.Join(ids, ", "), result.State)
		if len(carried) > 0 {
			_, _ = fmt.Fprintf(stdio.Stdout, "submit: carried sidecar file(s): %s\n", strings.Join(carried, ", "))
		}
		warnAutoMerge(stdio, "submit", result.AutoMergeNote)
		return 0
	}
}

// printCarriedClassification is S-6: the carried list, printed on the
// REFUSAL path with the classification each file was judged by.
//
// The list already existed — `submit` printed it on success only (:433
// before this phase), which is precisely the report's complaint: the tool
// knew exactly which fifteen files it was carrying and said so only once
// the write had already happened. A refusal that names the batch it refused
// is the difference between "fix this file" and "run the verb again and
// read the CI annotation".
func printCarriedClassification(w io.Writer, files []space.FileWrite) {
	_, _ = fmt.Fprintln(w, "submit: carried file(s), with the classification each was judged by:")
	for _, carried := range space.ClassifyCarriedBatch(files) {
		line := fmt.Sprintf("submit:   %s  [%s]", carried.Path, carried.Class)
		if carried.Entry.Role != "" {
			line += fmt.Sprintf(" role=%s", carried.Entry.Role)
		}
		_, _ = fmt.Fprintln(w, line)
	}
}

// SubmitUsageError is a resolvable usage error from ResolveSubmitTargets —
// callers map it to exit code 2 (usage) and print its message.
type SubmitUsageError struct{ msg string }

func (e *SubmitUsageError) Error() string { return e.msg }

// ResolveSubmitTargets is the SINGLE parser+resolver of `a2a submit`'s
// arg grammar (§7.2 OP-205/OP-220), shared by SubmitCommand.Run and the
// cmd/a2a wiring closure so neither drifts from the other:
//   - `submit --drafts`               -> every *.md under stagingDir
//   - `submit --batch <a...>`         -> each arg resolved (>=1 required)
//   - `submit <artifact>`             -> exactly one arg resolved
//
// Each non-flag arg is a staged-draft path OR a bare artifact id (resolved
// to <stagingDir>/<id>.md), per OP-205's own Input column. A malformed
// invocation returns a *SubmitUsageError.
func ResolveSubmitTargets(stagingDir string, args []string) ([]string, error) {
	targets, _, err := resolveSubmitArgs(stagingDir, args)
	return targets, err
}

// resolveSubmitArgs is ResolveSubmitTargets' one body, plus the one flag only
// the CLI verb reads: --timing, which asks `a2a submit` for its per-phase
// breakdown. The MCP caller of ResolveSubmitTargets accepts the flag and
// ignores it, as it ignores every other presentation flag.
func resolveSubmitArgs(stagingDir string, args []string) (targets []string, timing bool, err error) {
	fs := flag.NewFlagSet("submit", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	batch := fs.Bool("batch", false, "")
	drafts := fs.Bool("drafts", false, "")
	timingFlag := fs.Bool("timing", false, "")
	// Wave K fix (live run 6, "thirteen verbs refuse a flag written after
	// their positional argument"): parseArgsAnyOrder (cli.go), not a bare
	// fs.Parse(args) — `submit --batch <a...>` is the documented order,
	// but a batch of artifact ids written before --batch used to leave
	// the flag unset (flag.Parse stops at the first non-flag token) and
	// fall through to the single-artifact branch's fs.NArg() != 1 refusal.
	positional, err := parseArgsAnyOrder(fs, args)
	if err != nil {
		return nil, false, &SubmitUsageError{msg: "usage: a2a submit <artifact> | a2a submit --batch <artifact...> | a2a submit --drafts\n" + workflowLine("loop-send")}
	}
	timing = *timingFlag
	switch {
	case *drafts:
		entries, err := os.ReadDir(stagingDir)
		if err != nil {
			if os.IsNotExist(err) {
				return nil, timing, nil
			}
			return nil, timing, fmt.Errorf("cannot list %s: %w", stagingDir, err)
		}
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
				targets = append(targets, filepath.Join(stagingDir, e.Name()))
			}
		}
		return targets, timing, nil
	case *batch:
		if len(positional) == 0 {
			return nil, timing, &SubmitUsageError{msg: "usage: a2a submit --batch <artifact...>\n" + workflowLine("loop-send")}
		}
		targets = make([]string, 0, len(positional))
		for _, a := range positional {
			targets = append(targets, resolveSubmitTarget(stagingDir, a))
		}
		return targets, timing, nil
	default:
		if len(positional) != 1 {
			return nil, timing, &SubmitUsageError{msg: "usage: a2a submit <artifact> | a2a submit --batch <artifact...> | a2a submit --drafts\n" + workflowLine("loop-send")}
		}
		return []string{resolveSubmitTarget(stagingDir, positional[0])}, timing, nil
	}
}

// resolveSubmitTarget accepts either a staged-draft path or a bare artifact
// id (resolved to <stagingDir>/<id>.md), per §7.2 OP-205's Input column.
func resolveSubmitTarget(stagingDir, a string) string {
	if strings.Contains(a, "/") || strings.HasSuffix(a, ".md") {
		return a
	}
	return filepath.Join(stagingDir, a+".md")
}

// submitIsPlaceholder reports whether s is still an unfilled template
// placeholder (`<...>`, e.g. `<space-id>` in schemas/templates/v1/*.md's
// `space:` field) rather than a real — possibly wrong — value.
func submitIsPlaceholder(s string) bool {
	return strings.HasPrefix(s, "<") && strings.HasSuffix(s, ">")
}

func (c *SubmitCommand) loadItems(targets []string) ([]submitItem, error) {
	items := make([]submitItem, 0, len(targets))
	for _, path := range targets {
		raw, err := c.readFile(path)
		if err != nil {
			return nil, fmt.Errorf("cannot read %s: %w", path, err)
		}
		// Spec 06 AC2: the template's guidance comments are the drafting
		// agent's, not the artifact's. Strip them here — before anything below
		// validates or digests the bytes — and write the result back to the
		// staging file, so what is validated is what lands. A comment the
		// author wrote is kept; an already-clean draft is not rewritten.
		stripped, err := template.StripGuidance(raw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if !bytes.Equal(stripped, raw) {
			if err := c.writeFile(path, stripped, 0o644); err != nil {
				return nil, fmt.Errorf("cannot write %s: %w", path, err)
			}
			raw = stripped
		}
		fm, err := artifact.ParseFrontmatter(raw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		var probe submitEnvelopeProbe
		if err := yaml.Unmarshal(fm.YAML, &probe); err != nil {
			return nil, fmt.Errorf("%s: cannot decode envelope: %w", path, err)
		}
		items = append(items, submitItem{path: path, raw: raw, env: probe})
	}
	return items, nil
}

func (c *SubmitCommand) partitionByHistory(items []submitItem) (fresh []submitItem, alreadyDone []string, err error) {
	for _, it := range items {
		has, herr := c.legality.HasCommittedHistory(it.env.ID)
		if herr != nil {
			return nil, nil, fmt.Errorf("%s: cannot check committed history: %w", it.path, herr)
		}
		if has {
			alreadyDone = append(alreadyDone, it.env.ID)
			continue
		}
		fresh = append(fresh, it)
	}
	return fresh, alreadyDone, nil
}

// buildRequest assembles the ONE-commit SubmitRequest (D-026: the
// artifact file + its first lifecycle event, for every fresh item) and
// returns the sorted artifact ids included plus the space-relative paths
// of every contract sidecar file carried along (see
// template.ContractSidecarsFromStaging), for the caller's own messages.
//
// Batch branch key: SubmitRequest.ArtifactID names the deterministic
// branch a2a/<system>/<id>; the core API is single-artifact-shaped, so
// for a batch this phase joins every included artifact id with "+"
// (sorted, deterministic) — this phase's own convention, not defined by
// any core package; see this phase's Deviations report.
//
// ArtifactID/branch stability (idempotency): ArtifactID is derived solely
// from `ids` (each item's own `it.env.ID`, joined with "+"), never from
// `files` — carrying a contract's sidecars alongside contract.md adds
// entries to `files` only, so it cannot perturb the deterministic branch
// name a re-submit of the same artifact(s) resolves to.
func (c *SubmitCommand) buildRequest(fresh []submitItem) (space.SubmitRequest, []string, []string, error) {
	layout, err := space.NewLayout(c.ownSystem)
	if err != nil {
		return space.SubmitRequest{}, nil, nil, err
	}

	now := c.now()
	var files []space.FileWrite
	var ids []string
	var carried []string
	for _, it := range fresh {
		// An artifact minted under a previous id keeps its directory: its new
		// version is written beside it (space.Manifest.ArtifactSection), while
		// the event always lands under the writer's own section (layout above).
		idLayout, section, err := c.artifactLayout(it.env.ID)
		if err != nil {
			return space.SubmitRequest{}, nil, nil, fmt.Errorf("%s: %w", it.path, err)
		}
		sectionPath, err := submitSectionPath(idLayout, it.env.Type, it.env.ID)
		if err != nil {
			return space.SubmitRequest{}, nil, nil, fmt.Errorf("%s: %w", it.path, err)
		}
		files = append(files, space.FileWrite{Path: sectionPath, Content: it.raw})

		// D-D/POL-009: a contract's staged schema/** and fixtures/**
		// baseline (internal/cli/cmd_new.go's newScaffoldContractFiles)
		// must travel with contract.md, or a scaffolded contract is
		// refused the first time anyone publishes it (nothing else carries
		// those files into the space). The slug comes from the SAME
		// artifact.ParseID(id) submitSectionPath's own contract branch
		// already uses — never re-derived from it.path.
		if it.env.Type == "contract" {
			parsed, err := artifact.ParseID(it.env.ID)
			if err != nil {
				return space.SubmitRequest{}, nil, nil, fmt.Errorf("%s: %w", it.path, err)
			}
			sidecars, err := template.ContractSidecarsFromStaging(c.stagingDir, section, parsed.Slug)
			if err != nil {
				return space.SubmitRequest{}, nil, nil, fmt.Errorf("%s: %w", it.path, err)
			}
			for _, sc := range sidecars {
				carried = append(carried, sc.Path)
			}
			files = append(files, sidecars...)
		}

		transition, ok := submitFirstTransition[it.env.Type]
		if !ok {
			return space.SubmitRequest{}, nil, nil, fmt.Errorf("%s: unknown envelope type %q", it.path, it.env.Type)
		}
		kind, ok := submitFoldKind[it.env.Type]
		if !ok {
			return space.SubmitRequest{}, nil, nil, fmt.Errorf("%s: unknown envelope type %q", it.path, it.env.Type)
		}
		actor := fold.Actor{Kind: it.env.Actor.Kind, Name: it.env.Actor.Name, System: c.ownSystem}
		env := fold.Envelope{
			ID: it.env.ID, Kind: kind, From: it.env.From,
			To: toStringSlice(it.env.To), RequiredApprovers: it.env.RequiredApprovers,
		}
		// A draft minted before a rename says `from: <old id>`; the fold judges
		// the author as the system that holds that id now.
		env = c.legality.manifest.CanonicalEnvelope(env)
		evaluation := fold.EvaluateCandidate(kind, fold.NewResult(kind), fold.Event{
			Subject: it.env.ID, Transition: transition, Actor: actor,
		}, env, c.legality.membershipView)
		if evaluation.Verdict != fold.VerdictLegal {
			return space.SubmitRequest{}, nil, nil, errors.New(verdictRefusalMessage(it.env.ID, evaluation.Verdict))
		}
		eventID, err := artifact.MintULIDAt(now, c.entropy)
		if err != nil {
			return space.SubmitRequest{}, nil, nil, fmt.Errorf("cannot mint event id: %w", err)
		}
		eventDoc := submitEventDoc{
			Schema: "event/v1",
			Event:  eventID.String(),
			// Stamp the event's space from the artifact's OWN declared
			// space, never the connected-space id — the cross-space guard
			// above guarantees the whole batch shares one space, so this is
			// consistent and never falsified (wave-3 audit MED).
			Space:      it.env.Space,
			Subject:    it.env.ID,
			Transition: transition,
			State:      string(evaluation.Outcome),
			Actor:      submitEventActor{Kind: actor.Kind, Name: actor.Name, System: actor.System, Model: it.env.Actor.Model, Session: it.env.Actor.Session},
			At:         now.UTC().Format(time.RFC3339),
		}
		eventRaw, err := yaml.Marshal(eventDoc)
		if err != nil {
			return space.SubmitRequest{}, nil, nil, fmt.Errorf("cannot encode event for %s: %w", it.env.ID, err)
		}
		eventPath := layout.EventFile(now.UTC().Format("2006"), eventID.String())
		files = append(files, space.FileWrite{Path: eventPath, Content: eventRaw})
		ids = append(ids, it.env.ID)
	}
	sort.Strings(ids)

	commitMsg := fmt.Sprintf("a2a(%s): %s", fresh[0].env.Type, fresh[0].env.ID)
	if len(fresh) > 1 {
		commitMsg = fmt.Sprintf("a2a(batch): %s", strings.Join(ids, ", "))
	}

	// CC-085's min_binary_version guard (funnel.go step 1b) only fires
	// when SubmitRequest.MinBinaryVersion is non-empty — silently leaving
	// it empty would silently disarm that guard for every submit. The
	// connected space's own space.yaml (already fetched into the mirror
	// by `a2a connect`/`a2a sync`) is the pin's source of truth; read it
	// straight from the mirror's working tree root, same as
	// DoctorCommand's own "versions" check does.
	minBinaryVersion, err := c.readMinBinaryVersion()
	if err != nil {
		return space.SubmitRequest{}, nil, nil, fmt.Errorf("cannot read space.yaml min_binary_version pin: %w", err)
	}

	baseBranch := c.hostCfg.BaseBranch
	if baseBranch == "" {
		return space.SubmitRequest{}, nil, nil, fmt.Errorf("submit: %w", errMissingHostBaseBranch)
	}

	sort.Strings(carried)

	return space.SubmitRequest{
		RepoDir:           c.mirrorDir,
		System:            c.ownSystem,
		Verb:              "submit",
		ArtifactID:        strings.Join(ids, "+"),
		Files:             files,
		CommitMessage:     commitMsg,
		CommitAuthorName:  c.hostCfg.CommitAuthorName,
		CommitAuthorEmail: c.hostCfg.CommitAuthorEmail,
		RemoteURL:         c.hostCfg.RemoteURL,
		Repo:              c.hostCfg.Repo,
		BaseBranch:        baseBranch,
		PRTitle:           commitMsg,
		Credential:        c.hostCfg.Credential,
		MinBinaryVersion:  minBinaryVersion,
	}, ids, carried, nil
}

// readMinBinaryVersion reads and structurally parses <mirrorDir>/space.yaml
// for its min_binary_version pin (CC-085). A connected space's mirror
// always carries a space.yaml at its root (§4.2); a read/parse failure is
// therefore a real error, not silently treated as "no pin".
//
// This reads only the one scalar field it needs via its own minimal
// decode struct, rather than the full space.ParseManifest/Manifest
// shape: space.Manifest.Participants is a typed []Participant, and not
// every space.yaml in the wild is guaranteed to already satisfy that
// exact shape at read time (a permissive read here only ever wants
// min_binary_version) — the same "each layer owns its own minimal
// projection" idiom used throughout this codebase (see mirrorEvent's own
// doc comment in adapters.go).
func (c *SubmitCommand) readMinBinaryVersion() (string, error) {
	raw, err := c.readFile(filepath.Join(c.mirrorDir, "space.yaml"))
	if err != nil {
		return "", err
	}
	var probe struct {
		MinBinaryVersion string `yaml:"min_binary_version"`
	}
	if err := yaml.Unmarshal(raw, &probe); err != nil {
		return "", fmt.Errorf("space.yaml is not valid yaml: %w", err)
	}
	return probe.MinBinaryVersion, nil
}

// submitSectionPath resolves envType/id's committed space-relative path
// per §4.2's layout (internal/space/layout.go). Two of these shapes are
// not <system>/<dir>/<id>.md — the contract's fixed provides/<slug>/
// contract.md filename and the space-level decisions/<id>.md — and V2's
// CC-003 guard knows both via validate's own placement table; treating
// them as the default shape is what made every contract and every
// decision unsubmittable through v0.2.0 (fb-20260723-9ae145).
func submitSectionPath(layout space.Layout, envType, id string) (string, error) {
	switch envType {
	case "contract":
		parsed, err := artifact.ParseID(id)
		if err != nil {
			return "", err
		}
		return layout.ProvidesContract(parsed.Slug), nil
	case "requirement":
		return layout.Requires(id), nil
	case "decision":
		return space.Decision(id), nil
	case "question", "work_request", "handoff", "response", "announcement":
		return layout.Exchange(id), nil
	default:
		return "", fmt.Errorf("unknown envelope type %q", envType)
	}
}

// artifactLayout is the layout, and its section, the artifact id is written under.
func (c *SubmitCommand) artifactLayout(id string) (space.Layout, string, error) {
	section := c.ownSystem
	if parsed, err := artifact.ParseID(id); err == nil {
		section = c.legality.manifest.ArtifactSection(c.ownSystem, parsed.System)
	}
	layout, err := space.NewLayout(section)
	return layout, section, err
}

var _ Command = (*SubmitCommand)(nil)
