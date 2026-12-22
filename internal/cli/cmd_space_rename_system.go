// `a2a space rename-system` (devkit-asks-2026-11 P6, XW-devkit-20261130-07k3)
// and the own-config heal `a2a sync` shares with it. This file's package-level
// symbols are file-private and prefixed spaceRenameSystem*, so they cannot
// collide with the other space verbs' helpers.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/ydnikolaev/a2ahub/internal/artifact"
	"github.com/ydnikolaev/a2ahub/internal/cache"
	"github.com/ydnikolaev/a2ahub/internal/fold"
	"github.com/ydnikolaev/a2ahub/internal/host"
	"github.com/ydnikolaev/a2ahub/internal/space"
)

// spaceRenameSystemSharedHint is the repair named by every refusal that comes
// from a config shared by more than one space.
const spaceRenameSystemSharedHint = "run it in a repository connected to this space only (`a2a disconnect <id>` the others first), or rename the system in every connected space by hand"

// spaceRenameSystemSharedWith is the ids of the other spaces this repository is
// connected to. `.a2a/config.yaml` carries ONE `system:` for all of them, so a
// participant rename in one space would leave the others judging a system id
// they never heard of.
func spaceRenameSystemSharedWith(cfg space.ProjectConfig, spaceID string) []string {
	var others []string
	for _, ref := range cfg.Spaces {
		if ref.ID != spaceID {
			others = append(others, ref.ID)
		}
	}
	sort.Strings(others)
	return others
}

// spaceRenameSystemSharedText is the one line a refusal over a shared config
// says, naming the other spaces.
func spaceRenameSystemSharedText(oldID, newID string, others []string) string {
	return fmt.Sprintf("this repository's `system: %s` is shared by every space it is connected to, and it is also connected to %s, where the system is not renamed to %s", oldID, strings.Join(others, ", "), newID)
}

// spaceRenameSystemConsumesMaxBytes bounds the registry this verb reads from the
// mirror; a real consumes.yaml is a few hundred bytes.
const spaceRenameSystemConsumesMaxBytes = 1 << 20

// spaceRenameSystemListLimit is how many artifact ids the dry run names; the
// rest are counted.
const spaceRenameSystemListLimit = 20

// spaceArtifactReader is this file's consumer-side seam over the cache's
// read model (rails ISP/DI); *cache.Store satisfies it structurally. All three
// reads leave the human read cursor alone, so a dry run changes nothing.
type spaceArtifactReader interface {
	InboxSnapshot(ctx context.Context, actionableOnly bool) ([]cache.Item, error)
	OutboxSnapshot(ctx context.Context) ([]cache.Item, error)
	ExchangeArchiveSnapshot(ctx context.Context) ([]cache.Item, error)
}

// runRenameSystem implements `a2a space rename-system <old> <new> [--space
// <id>] [--dry-run] [--approve]`. Exit codes: 2 = usage; 1 = refused / not
// wired / write failure; 0 = renamed, already renamed, or a dry run.
//
// It renames a participant of a LOCAL space and is run from the renamed
// system's own repository (its config is the one that changes). The land is one
// funnel write: space.yaml gives the participant `system: new` and `section:
// new` and appends `old` to its `previous_ids`, `notification_routes` entries
// for `old` follow, and `<old>/consumes.yaml` is carried to
// `<new>/consumes.yaml`. No artifact or event file is touched: an artifact
// written before the rename keeps its id, its path and its bytes, and the
// participant owns the section of every id it has carried (spec 06 §11).
//
// The order follows runRename: a command that cannot act is refused first, an
// answer that needs no write (already renamed) comes before anything is
// judged, the edit is validated by the manifest engine, and only then is G4
// judged under the tip's mode. `--dry-run` returns before that judgement, so it
// needs no approval in a confirm space. The write floor is not raised (plan P6
// item 6).
func (c *SpaceCommand) runRenameSystem(ctx context.Context, args []string, stdio IO) int {
	const usage = "usage: a2a space rename-system <old> <new> [--space <id>] [--dry-run] [--approve]"
	fset := flag.NewFlagSet("space rename-system", flag.ContinueOnError)
	fset.SetOutput(stdio.Stderr)
	spaceFlag := fset.String("space", "", "the space's id (defaults to the connected space)")
	dryRun := fset.Bool("dry-run", false, "list everything the rename touches and change nothing")
	approve := fset.Bool("approve", false, "approve the manifest change (G4) this write makes (confirm spaces)")
	positionals, err := parseArgsAnyOrder(fset, args)
	if err != nil {
		return 2
	}
	if len(positionals) != 2 {
		_, _ = fmt.Fprintln(stdio.Stderr, usage)
		return 2
	}
	oldID, newID := positionals[0], positionals[1]
	verb := "space rename-system " + oldID + " " + newID
	if wiredErr := c.spaceUpdateWired(); wiredErr != nil {
		return spaceRefuse(stdio, "space rename-system", wiredErr.Error(),
			"register the space with `a2a connect <url-or-path-of-the-space-repository>`, then re-run `a2a "+verb+"`")
	}
	// Refuse by the host's own declaration, never by the shape of its URL. The
	// wiring check comes first: an unwired command must not read as a hosted
	// space.
	if !c.Caps.OnThisMachine {
		return spaceRefuse(stdio, verb,
			fmt.Sprintf("%s is hosted, not on this machine: its CODEOWNERS and CI secrets are keyed on the section directories, so moving a participant to a new section would leave both pointing at the old one", c.SpaceID),
			"only a space on this machine can rename a participant in place; on a hosted space, join under the new id and `a2a space leave` the old one")
	}
	if code, refused := gateApproveHasNoEffect(stdio, "space rename-system", *approve, c.Caps.ReviewsWrites); refused {
		return code
	}
	if c.HostCfg.BaseBranch == "" {
		_, _ = fmt.Fprintf(stdio.Stderr, "space rename-system: %v\n", errMissingHostBaseBranch)
		return 1
	}
	raw, tip, code := c.spaceTipManifest(stdio, "space rename-system")
	if code != 0 {
		return code
	}
	if *spaceFlag != "" && *spaceFlag != c.SpaceID && *spaceFlag != tip.Space && !tip.HasPreviousSpaceID(*spaceFlag) {
		_, _ = fmt.Fprintf(stdio.Stderr, "space rename-system: unknown space %q (connected space is %q)\n", *spaceFlag, c.SpaceID)
		return 1
	}

	// Already renamed: answered before anything is judged, and this
	// repository's own config is still caught up, because the land may have
	// succeeded and the heal not (a crash between the two).
	if renamed := spaceRenameSystemParticipant(tip, newID); renamed != nil && slices.Contains(renamed.PreviousSystemIDs(), oldID) {
		if !*dryRun && c.OwnSystem == oldID && !c.spaceRenameSystemHealOwnConfig(stdio, newID) {
			return 1
		}
		_, _ = fmt.Fprintf(stdio.Stdout, "space rename-system: already renamed: %s is now %s (previously %s)\n", oldID, newID, strings.Join(renamed.PreviousSystemIDs(), ", "))
		return 0
	}
	// Renamed again since: newID is itself a previous id of the participant that
	// carries oldID, so the chain moved on past the id this run names. The answer
	// is that participant's current id, never a refusal of the id it passed through.
	if current := tip.CanonicalSystem(newID); current != newID && oldID != newID {
		if later := spaceRenameSystemParticipant(tip, current); later != nil &&
			slices.Contains(later.PreviousSystemIDs(), oldID) && slices.Contains(later.PreviousSystemIDs(), newID) {
			if !*dryRun && c.OwnSystem == oldID && !c.spaceRenameSystemHealOwnConfig(stdio, current) {
				return 1
			}
			_, _ = fmt.Fprintf(stdio.Stdout, "space rename-system: already renamed: %s became %s and was renamed again since; it is now %s (previously %s)\n", oldID, newID, current, strings.Join(later.PreviousSystemIDs(), ", "))
			return 0
		}
	}
	if oldID == newID {
		_, _ = fmt.Fprintln(stdio.Stderr, usage)
		return 2
	}
	if c.OwnSystem != oldID {
		return spaceRefuse(stdio, verb,
			fmt.Sprintf("this repository's system is %q, not %q: only the renamed system renames itself, because its own config is the one that changes", c.OwnSystem, oldID),
			"run it in the repository whose `.a2a/config.yaml` says `system: "+oldID+"`")
	}
	participant := spaceRenameSystemParticipant(tip, oldID)
	switch {
	case participant == nil:
		return spaceRefuse(stdio, verb,
			fmt.Sprintf("%s is not a participant of %s (participants: %s)", oldID, c.SpaceID, spaceParticipantIDs(tip)),
			"name the system whose repository you are in, as `a2a space join` registered it")
	case participant.Status != fold.MembershipMember:
		return spaceRefuse(stdio, verb,
			fmt.Sprintf("%s has left %s; a left participant keeps its section read-only and is not renamed", oldID, c.SpaceID),
			"rejoin under the new id with `a2a space join` instead")
	}
	if space.ReservedTopLevelName(newID) {
		return spaceRefuse(stdio, verb,
			fmt.Sprintf("%q is a top-level name every space has (decisions/, vendored/, space.yaml, …), and a participant's section directory must never be one", newID),
			"choose an id such as `mysystem`, then re-run `a2a "+verb+"`")
	}
	for _, p := range tip.Participants {
		if p.System == newID || slices.Contains(p.PreviousSystemIDs(), newID) {
			return spaceRefuse(stdio, verb,
				fmt.Sprintf("%q is already %s of %s's participants (current or previous id), and one id must never name two systems", newID, spaceRenameSystemWhose(p, newID), p.System),
				"choose an id no participant has carried (`a2a space show` lists them)")
		}
	}

	// fb-20261110-732823: the NEW id must be able to mint artifact ids, so it
	// is judged by the artifact grammar (no hyphen), not by the wider manifest
	// pattern. The OLD id is deliberately not judged: renaming a hyphenated
	// `my-project` to `myproject` is the way out of that mistake. Placed after
	// the holders check so an id another participant already holds still gets
	// the more specific refusal.
	if !artifact.IsValidSystem(newID) {
		return spaceRefuse(stdio, verb,
			fmt.Sprintf("%q is not a system id: it must be %s, because artifact ids cannot be minted from any other", newID, artifact.SystemGrammar),
			"choose an id such as `mysystem`, then re-run `a2a "+verb+"`")
	}

	// `.a2a/config.yaml` has ONE `system:` for every connected space: refused
	// before anything lands, because a rename that landed here and could not be
	// followed by the config would leave the other spaces on an unknown id.
	if c.ProjectConfigPath != "" {
		cfg, cfgErr := space.LoadProjectConfig(c.ProjectConfigPath)
		if cfgErr != nil {
			return spaceRefuse(stdio, verb,
				fmt.Sprintf("%s could not be read, so this repository's config could not follow the rename: %v", c.ProjectConfigPath, cfgErr),
				"repair the file, then re-run `a2a "+verb+"`")
		}
		if others := spaceRenameSystemSharedWith(cfg, c.SpaceID); len(others) > 0 {
			return spaceRefuse(stdio, verb, spaceRenameSystemSharedText(oldID, newID, others), spaceRenameSystemSharedHint)
		}
	}

	candidate, editErr := spaceRenameSystemManifest(raw, oldID, newID)
	if editErr != nil {
		return spaceRefuse(stdio, verb, editErr.Error(),
			"report the manifest's shape with `a2a feedback new` — this verb edits one participant entry, its `previous_ids` and the `for:` of notification routes, and nothing else")
	}
	files := []space.FileWrite{{Path: "space.yaml", Content: candidate}}
	consumes, consumesErr := c.spaceRenameSystemConsumesMove(oldID, newID)
	if consumesErr != nil {
		return spaceRefuse(stdio, verb, consumesErr.Error(),
			"repair "+path.Join(oldID, "consumes.yaml")+" in the space repository, run `a2a sync`, then re-run `a2a "+verb+"`")
	}
	if consumes != nil {
		files = append(files, *consumes)
	}
	if c.Engine == nil {
		_, _ = fmt.Fprintln(stdio.Stderr, "space rename-system: not wired (no manifest validator) — this build cannot validate the edited space.yaml")
		return 1
	}
	res, validateErr := c.Engine.ValidateManifest(candidate)
	if validateErr != nil {
		return spaceRefuse(stdio, "space rename-system: validate the edited space.yaml",
			fmt.Sprintf("the manifest validator itself failed: %v", validateErr),
			"the validator and schema are embedded in this binary, so this is a build defect — run `a2a update` to install a release build and re-run `a2a "+verb+"`; if it persists, report it with `a2a feedback new`")
	}
	if !res.Valid {
		for _, v := range res.Violations {
			spaceRefuse(stdio, verb, v.Code+": "+spaceRenameViolationText(v),
				"fix the value named above in the space repository's space.yaml, then re-run `a2a "+verb+"`")
		}
		return 1
	}

	if *dryRun {
		c.spaceRenameSystemDryRun(ctx, stdio, tip, oldID, newID, files, consumes != nil)
		return 0
	}

	approvedGates, gateCode, refused := gateJudgeWrite(stdio, "space rename-system", tip.EffectiveGates(c.Caps.ReviewsWrites), []string{spaceGateManifest}, *approve)
	if refused {
		return gateCode
	}
	commitMsg := "a2a(space-rename-system): rename " + oldID + " to " + newID
	funnel := c.Funnel
	if c.LandFunnelFor != nil {
		landFunnel, openErr := c.LandFunnelFor(newID)
		if openErr != nil {
			return spaceRefuse(stdio, "space rename-system: open the space as "+newID,
				openErr.Error(),
				"run `a2a doctor` to check the connected space, then re-run `a2a "+verb+"` — it is safe to repeat")
		}
		funnel = landFunnel
	}
	result, submitErr := funnel.Submit(ctx, space.SubmitRequest{
		RepoDir: c.MirrorDir,
		// The renamed participant's NEW id: the land writes under <new>/, which
		// is then its own section, and (LandFunnelFor) is authored as it. The
		// commit author name stays this repository's config id, which is still
		// the old one at this point.
		System:                   newID,
		Verb:                     "space-rename-system",
		ArtifactID:               "rename-" + oldID + "-to-" + newID,
		Files:                    files,
		CommitMessage:            commitMsg,
		CommitAuthorName:         c.HostCfg.CommitAuthorName,
		CommitAuthorEmail:        c.HostCfg.CommitAuthorEmail,
		RemoteURL:                c.HostCfg.RemoteURL,
		Repo:                     c.HostCfg.Repo,
		BaseBranch:               c.HostCfg.BaseBranch,
		PRTitle:                  commitMsg,
		PRBody:                   "a2a space rename-system: participant `" + oldID + "` becomes `" + newID + "`; `" + oldID + "` is kept in its `previous_ids` so its history and addresses still resolve. No artifact or event is rewritten.\n",
		Credential:               c.HostCfg.Credential,
		MinBinaryVersion:         tip.MinBinaryVersion,
		AllowSpaceInfrastructure: true,
		ApprovedGates:            approvedGates,
	})
	if submitErr != nil {
		return spaceRefuse(stdio, "space rename-system: submit the rename of "+oldID,
			submitErr.Error(),
			"fix the cause named above (`a2a doctor` checks the credential and the connected space), then re-run `a2a "+verb+"` — it is safe to repeat")
	}
	if result.State == space.WriteStateAlreadyOpen || result.State == space.WriteStateAlreadyMerged {
		_, _ = fmt.Fprintf(stdio.Stdout, "space rename-system: already submitted (PR %s, %s)\n", result.PRURL, result.State)
		return 0
	}
	if result.State != space.WriteStateMerged {
		// The config follows the space, and the space has not changed yet: a
		// pending or unconfirmed write may still be refused or reverted, and a
		// config already on the new id would then name a participant that never
		// became it. `a2a sync` repeats the heal once the rename is on main.
		_, _ = fmt.Fprintf(stdio.Stdout, "space rename-system: %s -> %s submitted, not merged yet (state %s, PR %s); %s is left saying system: %s — run `a2a sync` once the PR has merged\n", oldID, newID, result.State, result.PRURL, c.ProjectConfigPath, oldID)
		return 0
	}
	_, _ = fmt.Fprintf(stdio.Stdout, "space rename-system: renamed %s to %s (space.yaml updated, %s kept in previous_ids; no artifact or event was rewritten)\n", oldID, newID, oldID)
	if consumes != nil {
		_, _ = fmt.Fprintf(stdio.Stdout, "space rename-system: %s carries the dependencies %s/consumes.yaml declared; the old file stays in history\n", consumes.Path, oldID)
	}
	c.spaceRenameSystemHealOwnConfig(stdio, newID)
	for _, p := range tip.Participants {
		if p.Status == fold.MembershipMember && p.System != oldID {
			_, _ = fmt.Fprintf(stdio.Stdout, "space rename-system: %s runs `a2a sync` once in its own repository\n", p.System)
		}
	}
	return 0
}

// spaceRenameSystemParticipant is the participant whose current system is id,
// or nil.
func spaceRenameSystemParticipant(m space.Manifest, id string) *space.Participant {
	for i := range m.Participants {
		if m.Participants[i].System == id {
			return &m.Participants[i]
		}
	}
	return nil
}

// spaceRenameSystemWhose words how a participant holds an id, for a refusal.
func spaceRenameSystemWhose(p space.Participant, id string) string {
	if p.System == id {
		return "one"
	}
	return "a previous id of one"
}

// spaceRenameSystemConsumesMove is the write that carries <old>/consumes.yaml to
// <new>/consumes.yaml with its `system:` field rewritten, or nil when the old
// section has no registry. The registry is a mutable per-system file, not
// history, so it moves with the id; the funnel deletes only a contract's
// sidecar files, so the old copy stays where it was committed (and is read by
// nothing once the participant's section is the new one).
func (c *SpaceCommand) spaceRenameSystemConsumesMove(oldID, newID string) (*space.FileWrite, error) {
	oldPath := path.Join(oldID, "consumes.yaml")
	newPath := path.Join(newID, "consumes.yaml")
	oldRaw, err := readBoundedFile(filepath.Join(c.MirrorDir, oldID, "consumes.yaml"), spaceRenameSystemConsumesMaxBytes)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	case err != nil:
		// Unreadable is not absent: carrying nothing would silently drop the
		// registry from the renamed participant.
		return nil, fmt.Errorf("cannot read %s: %w", oldPath, err)
	}
	switch _, statErr := os.Stat(filepath.Join(c.MirrorDir, newID, "consumes.yaml")); {
	case statErr == nil:
		return nil, fmt.Errorf("%s already exists, and this verb would overwrite it", newPath)
	case !errors.Is(statErr, fs.ErrNotExist):
		return nil, fmt.Errorf("cannot tell whether %s already exists: %w", newPath, statErr)
	}
	moved, err := spaceRenameSystemConsumes(oldRaw, oldID, newID)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", oldPath, err)
	}
	return &space.FileWrite{Path: newPath, Content: moved}, nil
}

// spaceRenameSystemHealOwnConfig brings this repository's own config up to the
// rename the space has just landed (or had already landed): `system:` takes the
// new id. A failure is reported but never undoes the rename, which is already on
// the space; `a2a sync` repeats the heal.
func (c *SpaceCommand) spaceRenameSystemHealOwnConfig(stdio IO, newID string) bool {
	if c.ProjectConfigPath == "" {
		return true
	}
	cfg, err := space.LoadProjectConfig(c.ProjectConfigPath)
	if err != nil {
		spaceRefuse(stdio, "space rename-system: update this project's config after the rename landed",
			fmt.Sprintf("the rename is on the space, but %s could not be read: %v", c.ProjectConfigPath, err),
			"run `a2a sync`, which repeats the config update")
		return false
	}
	if others := spaceRenameSystemSharedWith(cfg, c.SpaceID); len(others) > 0 && cfg.System != newID {
		spaceRefuse(stdio, "space rename-system: update this project's config after the rename landed",
			spaceRenameSystemSharedText(cfg.System, newID, others), spaceRenameSystemSharedHint)
		return false
	}
	healed, err := spaceRenameSystemHealer{configPath: c.ProjectConfigPath, writeFile: c.writeFile}.heal(&cfg, newID)
	if err != nil {
		spaceRefuse(stdio, "space rename-system: update this project's config after the rename landed",
			fmt.Sprintf("the rename is on the space, but writing %s failed: %v", c.ProjectConfigPath, err),
			"run `a2a sync`, which repeats the config update")
		return false
	}
	if healed {
		_, _ = fmt.Fprintf(stdio.Stdout, "space rename-system: %s now says system: %s\n", c.ProjectConfigPath, newID)
	}
	return true
}

// spaceRenameSystemHealer carries the path and write seam an own-system heal
// uses. It is the ONE heal: the verb runs it for the repository that made the
// rename, and `a2a sync` runs it for every other checkout of that system.
type spaceRenameSystemHealer struct {
	configPath string
	writeFile  func(path string, data []byte, perm os.FileMode) error
}

// heal sets cfg's own system to newID and writes the config. It reports false,
// with no error, when cfg already names newID (an earlier heal already ran, which
// is what makes a second sync a no-op).
func (h spaceRenameSystemHealer) heal(cfg *space.ProjectConfig, newID string) (bool, error) {
	if cfg.System == newID {
		return false, nil
	}
	healed := *cfg
	healed.System = newID
	raw, err := yaml.Marshal(healed)
	if err != nil {
		return false, fmt.Errorf("cannot encode config: %w", err)
	}
	write := h.writeFile
	if write == nil {
		write = atomicWriteFile
	}
	if err := write(h.configPath, raw, 0o644); err != nil {
		return false, fmt.Errorf("cannot write %s: %w", h.configPath, err)
	}
	*cfg = healed
	return true, nil
}

// spaceRenameSystemDryRun prints everything a participant rename touches and
// changes nothing: the ids, the files the land writes, the artifacts that name
// the old id, what stays put, and the step each member takes.
func (c *SpaceCommand) spaceRenameSystemDryRun(ctx context.Context, stdio IO, tip space.Manifest, oldID, newID string, files []space.FileWrite, movesConsumes bool) {
	out := func(format string, args ...any) {
		_, _ = fmt.Fprintf(stdio.Stdout, "space rename-system: "+format+"\n", args...)
	}
	out("dry run — %s -> %s; nothing is written, landed or approved", oldID, newID)
	for _, f := range files {
		switch f.Path {
		case "space.yaml":
			out("file changed: space.yaml — the participant becomes system %s, section %s, and %s joins its `previous_ids`", newID, newID, oldID)
		default:
			out("file written: %s — %s/consumes.yaml carried over with its `system:` rewritten (the old file stays in history)", f.Path, oldID)
		}
	}
	if !movesConsumes {
		out("no %s/consumes.yaml to carry over", oldID)
	}
	out("not changed: artifacts, events, and the repository itself (%s)", host.RedactURL(c.HostCfg.RemoteURL))
	ids, readErr := c.spaceRenameSystemNamingArtifacts(ctx, oldID)
	switch {
	case readErr != nil:
		out("artifacts naming %s: could not be read (%v) — they are not listed, and none is rewritten", oldID, readErr)
	case len(ids) == 0:
		out("artifacts naming %s: none (authored from it or addressed to it)", oldID)
	default:
		shown := ids
		if len(shown) > spaceRenameSystemListLimit {
			shown = shown[:spaceRenameSystemListLimit]
		}
		out("artifacts naming %s (%d, authored from it or addressed to it; none is rewritten and each keeps its id and path): %s", oldID, len(ids), strings.Join(shown, ", "))
		if len(ids) > len(shown) {
			out("  … and %d more", len(ids)-len(shown))
		}
	}
	if c.ProjectConfigPath != "" {
		out("this repository: %s — `system: %s` becomes `system: %s`", c.ProjectConfigPath, oldID, newID)
	}
	for _, p := range tip.Participants {
		if p.Status == fold.MembershipMember && p.System != oldID {
			out("next for %s: `a2a sync` in its repository", p.System)
		}
	}
	out("to apply: a2a space rename-system %s %s --approve", oldID, newID)
}

// spaceRenameSystemNamingArtifacts is the sorted ids of this space's artifacts
// authored from id or addressed to it, read through the cache's passive
// snapshots (the inbox and outbox reads that leave the read cursor alone, plus
// the terminal archive), never a walker of its own. A nil reader is an error,
// not an empty list: "could not read" must not look like "nothing names it".
func (c *SpaceCommand) spaceRenameSystemNamingArtifacts(ctx context.Context, id string) ([]string, error) {
	if c.Artifacts == nil {
		if c.ArtifactsErr != nil {
			return nil, fmt.Errorf("the cache is not available: %w", c.ArtifactsErr)
		}
		return nil, fmt.Errorf("no cache is wired to this command")
	}
	var items []cache.Item
	inbox, err := c.Artifacts.InboxSnapshot(ctx, false)
	if err != nil {
		return nil, err
	}
	outbox, err := c.Artifacts.OutboxSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	archive, err := c.Artifacts.ExchangeArchiveSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	items = append(append(append(items, inbox...), outbox...), archive...)
	seen := map[string]bool{}
	var ids []string
	for _, item := range items {
		if item.Space != c.SpaceID || seen[item.ID] {
			continue
		}
		if item.From == id || slices.Contains(item.To, id) {
			seen[item.ID] = true
			ids = append(ids, item.ID)
		}
	}
	sort.Strings(ids)
	return ids, nil
}

// spaceRenameSystemSpan is one participant entry: the lines from its `- ` line
// to the last indented line of the entry.
type spaceRenameSystemSpan struct{ from, to int }

// spaceRenameSystemSpans finds the block list under the top-level
// `participants:` key and returns each entry's span.
func spaceRenameSystemSpans(lines []string) ([]spaceRenameSystemSpan, error) {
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
	var entries []spaceRenameSystemSpan
	entryIndent := -1
	for i := hdr + 1; i < len(lines); i++ {
		l := lines[i]
		trimmed := strings.TrimSpace(l)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		// A `- ` line opens an entry only at the list's own indentation: a deeper
		// one is an item of a list inside the entry (its `previous_ids:`).
		indent := len(l) - len(strings.TrimLeft(l, " \t"))
		if (strings.HasPrefix(trimmed, "- ") || trimmed == "-") && (entryIndent < 0 || indent <= entryIndent) {
			entryIndent = indent
			entries = append(entries, spaceRenameSystemSpan{i, i + 1})
			continue
		}
		if l[0] != ' ' && l[0] != '\t' {
			break
		}
		if len(entries) > 0 {
			entries[len(entries)-1].to = i + 1
		}
	}
	return entries, nil
}

// spaceRenameSystemEntry locates the one participant entry whose `system:` is
// id, in either the flow-row or the block form.
func spaceRenameSystemEntry(lines []string, id string) (spaceRenameSystemSpan, error) {
	spans, err := spaceRenameSystemSpans(lines)
	if err != nil {
		return spaceRenameSystemSpan{}, err
	}
	field := regexp.MustCompile(`(^|[\s{,-])system:\s*['"]?` + regexp.QuoteMeta(id) + `['"]?\s*($|[,}#])`)
	found := spaceRenameSystemSpan{from: -1}
	for _, e := range spans {
		for i := e.from; i < e.to; i++ {
			if !field.MatchString(lines[i]) {
				continue
			}
			if found.from >= 0 {
				return spaceRenameSystemSpan{}, fmt.Errorf("space.yaml lists %s more than once", id)
			}
			found = e
			break
		}
	}
	if found.from < 0 {
		return spaceRenameSystemSpan{}, fmt.Errorf("no participant entry for %s was found in a form this verb can edit in place", id)
	}
	return found, nil
}

// spaceRenameSystemFlowToBlock rewrites one `- {k: v, …}` participant row as a
// block entry, key order kept, so the entry can carry a block `previous_ids`
// list. A trailing comment stays on the first line.
func spaceRenameSystemFlowToBlock(line string) ([]string, error) {
	indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
	body := strings.TrimSpace(line)
	body = strings.TrimSpace(strings.TrimPrefix(body, "-"))
	end := strings.LastIndex(body, "}")
	if !strings.HasPrefix(body, "{") || end < 0 {
		return nil, fmt.Errorf("the participant row %q is not in a form this verb can edit in place", strings.TrimSpace(line))
	}
	tail := strings.TrimSpace(body[end+1:])
	if tail != "" && !strings.HasPrefix(tail, "#") {
		return nil, fmt.Errorf("the participant row %q is not in a form this verb can edit in place", strings.TrimSpace(line))
	}
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(body[:end+1]), &doc); err != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("the participant row %q does not parse as a mapping", strings.TrimSpace(line))
	}
	pairs := doc.Content[0].Content
	out := make([]string, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		key, value := pairs[i], pairs[i+1]
		encoded, err := yaml.Marshal(value)
		text := strings.TrimSpace(string(encoded))
		if err != nil || strings.Contains(text, "\n") {
			return nil, fmt.Errorf("the participant row's %q value cannot be written on one line", key.Value)
		}
		lead := indent + "  "
		if i == 0 {
			lead = indent + "- "
		}
		out = append(out, lead+key.Value+": "+text)
	}
	if tail != "" {
		out[0] += "  " + tail
	}
	return out, nil
}

// spaceRenameSystemManifest applies one participant rename to raw space.yaml by
// text surgery, never a marshal round trip (the manifest is the space's own
// file; re-encoding it would drop the template's comments and key order): the
// participant entry takes `system:` and `section:` newID and its `previous_ids`
// gains oldID (a flow row is first written out as a block entry so the list can
// be a block), and every `notification_routes` `for: oldID` follows. The result
// must read back as exactly that change: the one participant moved, its other
// fields, every other participant, the routes and every other key unchanged.
func spaceRenameSystemManifest(raw []byte, oldID, newID string) ([]byte, error) {
	before, err := space.ParseManifest(raw)
	if err != nil {
		return nil, fmt.Errorf("space.yaml is unreadable: %w", err)
	}
	pi := slices.IndexFunc(before.Participants, func(p space.Participant) bool { return p.System == oldID })
	if pi < 0 {
		return nil, fmt.Errorf("space.yaml has no participant %s", oldID)
	}
	if prev := before.Participants[pi].PreviousIDs; prev != nil {
		if _, isList := prev.([]any); !isList {
			return nil, fmt.Errorf("the `previous_ids:` of participant %s is not a list, so this verb cannot add to it", oldID)
		}
	}
	lines := strings.Split(string(raw), "\n")
	entry, err := spaceRenameSystemEntry(lines, oldID)
	if err != nil {
		return nil, err
	}
	if entry.to-entry.from == 1 && strings.HasPrefix(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(lines[entry.from]), "-")), "{") {
		block, err := spaceRenameSystemFlowToBlock(lines[entry.from])
		if err != nil {
			return nil, err
		}
		lines = append(append(append([]string{}, lines[:entry.from]...), block...), lines[entry.from+1:]...)
		if entry, err = spaceRenameSystemEntry(lines, oldID); err != nil {
			return nil, err
		}
	}

	systemRe := regexp.MustCompile(`^(\s*(?:-\s+)?)system:(\s*)(['"]?)` + regexp.QuoteMeta(oldID) + `(['"]?)(\s*(?:#.*)?)$`)
	sectionRe := regexp.MustCompile(`^(\s*(?:-\s+)?)section:(\s*)(['"]?)[^'"#\s]*(['"]?)(\s*(?:#.*)?)$`)
	keyIndent := ""
	systemAt, sectionAt := -1, -1
	for i := entry.from; i < entry.to; i++ {
		if m := systemRe.FindStringSubmatch(lines[i]); m != nil {
			systemAt = i
			keyIndent = strings.Repeat(" ", len(m[1]))
			lines[i] = m[1] + "system:" + m[2] + m[3] + newID + m[4] + m[5]
		} else if m := sectionRe.FindStringSubmatch(lines[i]); m != nil {
			sectionAt = i
			lines[i] = m[1] + "section:" + m[2] + m[3] + newID + m[4] + m[5]
		}
	}
	if systemAt < 0 || sectionAt < 0 {
		return nil, fmt.Errorf("the participant entry for %s has no `system:` and `section:` lines this verb can edit in place", oldID)
	}

	spaceRenameSystemOwners(lines, entry, keyIndent, oldID, newID)

	previousRe := regexp.MustCompile(`^` + regexp.QuoteMeta(keyIndent) + `previous_ids:(.*)$`)
	previousAt := -1
	for i := entry.from; i < entry.to; i++ {
		if previousRe.MatchString(lines[i]) {
			previousAt = i
			break
		}
	}
	if previousAt < 0 {
		at := entry.to
		lines = append(lines[:at:at], append([]string{keyIndent + "previous_ids:", keyIndent + "  - " + oldID}, lines[at:]...)...)
	} else {
		rest := previousRe.FindStringSubmatch(lines[previousAt])[1]
		body, comment := rest, ""
		if i := strings.Index(rest, "#"); i >= 0 {
			body, comment = rest[:i], rest[i:]
		}
		body = strings.TrimSpace(body)
		switch {
		case body == "":
			itemIndent, last := keyIndent+"  ", previousAt
			firstItem := true
			for i := previousAt + 1; i < entry.to; i++ {
				trimmed := strings.TrimSpace(lines[i])
				if !strings.HasPrefix(trimmed, "- ") && trimmed != "-" {
					break
				}
				if firstItem {
					itemIndent = lines[i][:len(lines[i])-len(strings.TrimLeft(lines[i], " \t"))]
					firstItem = false
				}
				last = i
			}
			lines = append(lines[:last+1:last+1], append([]string{itemIndent + "- " + oldID}, lines[last+1:]...)...)
		case strings.HasPrefix(body, "[") && strings.HasSuffix(body, "]"):
			inner := strings.TrimSpace(body[1 : len(body)-1])
			item := oldID
			if inner != "" {
				item = inner + ", " + oldID
			}
			lines[previousAt] = keyIndent + "previous_ids: [" + item + "]"
			if comment != "" {
				lines[previousAt] += " " + comment
			}
		default:
			return nil, fmt.Errorf("the `previous_ids:` of participant %s is %q, a form this verb cannot add to in place", oldID, body)
		}
	}
	lines = spaceRenameSystemRoutes(lines, oldID, newID)
	updated := []byte(strings.Join(lines, "\n"))

	after, err := space.ParseManifest(updated)
	if err != nil {
		return nil, fmt.Errorf("the edited space.yaml does not parse: %w", err)
	}
	failed := fmt.Errorf("could not rename %s in space.yaml in place", oldID)
	if len(after.Participants) != len(before.Participants) {
		return nil, failed
	}
	for i, p := range after.Participants {
		want := before.Participants[i]
		if i == pi {
			wantPrevious := append(want.PreviousSystemIDs(), oldID)
			if p.System != newID || p.Section != newID || !reflect.DeepEqual(p.PreviousSystemIDs(), wantPrevious) {
				return nil, failed
			}
			want.System, want.Section = newID, newID
			want.PreviousIDs, p.PreviousIDs = nil, nil
			want.Owners = spaceRenameSystemOwnerList(want.Owners, oldID, newID)
		}
		if !reflect.DeepEqual(p, want) {
			return nil, failed
		}
	}
	wantRoutes := slices.Clone(before.NotificationRoutes)
	for i := range wantRoutes {
		if wantRoutes[i].For == oldID {
			wantRoutes[i].For = newID
		}
	}
	if !reflect.DeepEqual(after.NotificationRoutes, wantRoutes) {
		return nil, failed
	}
	if err := spaceRenameSystemLineDiff(strings.Split(string(raw), "\n"), lines, oldID, newID); err != nil {
		return nil, err
	}
	same, other := before, after
	same.Participants, other.Participants = nil, nil
	same.NotificationRoutes, other.NotificationRoutes = nil, nil
	same.Raw, other.Raw = nil, nil
	if !reflect.DeepEqual(same, other) {
		return nil, fmt.Errorf("could not rename %s in space.yaml without changing another field", oldID)
	}
	return updated, nil
}

// spaceRenameSystemOwnerList maps the one owner entry `local:<old>` of a renamed
// participant to `local:<new>` and leaves every other entry as it is. A local
// land authors as `local:<system>` and V3 maps that author to a system through
// the participant's `owners`, so the entry must follow the id or every later
// write by the renamed system is refused as unmapped.
func spaceRenameSystemOwnerList(owners []string, oldID, newID string) []string {
	out := slices.Clone(owners)
	for i, o := range out {
		if o == "local:"+oldID {
			out[i] = "local:" + newID
		}
	}
	return out
}

// spaceRenameSystemOwners rewrites the exact `local:<old>` item of the entry's
// `owners:` list to `local:<new>`, in place and line for line, in the inline
// flow form and the block form alike, keeping quotes and comments. Any other
// owner (`local:<old>-2`, a login) is left untouched.
func spaceRenameSystemOwners(lines []string, entry spaceRenameSystemSpan, keyIndent, oldID, newID string) {
	ownersRe := regexp.MustCompile(`^` + regexp.QuoteMeta(keyIndent) + `owners:(.*)$`)
	itemRe := regexp.MustCompile(`(^|[\[\s,-])(['"]?)local:` + regexp.QuoteMeta(oldID) + `(['"]?)(\s*(?:[,\]#]|$))`)
	rewrite := func(i int) { lines[i] = itemRe.ReplaceAllString(lines[i], "${1}${2}local:"+newID+"${3}${4}") }
	for i := entry.from; i < entry.to; i++ {
		m := ownersRe.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		if body := strings.TrimSpace(m[1]); body != "" && !strings.HasPrefix(body, "#") {
			rewrite(i)
			return
		}
		for j := i + 1; j < entry.to; j++ {
			trimmed := strings.TrimSpace(lines[j])
			if !strings.HasPrefix(trimmed, "- ") && trimmed != "-" {
				break
			}
			rewrite(j)
		}
		return
	}
}

// spaceRenameSystemLineDiff refuses an edit that changed any line outside the
// renamed participant's entry and the `for:` values of notification routes. The
// value-level read-back proves the parsed meaning; this proves nothing else in
// the file moved (a comment, a key order, a sibling entry's formatting).
func spaceRenameSystemLineDiff(inputLines, outputLines []string, oldID, newID string) error {
	inEntry, err := spaceRenameSystemEntry(inputLines, oldID)
	if err != nil {
		return err
	}
	outEntry, err := spaceRenameSystemEntry(outputLines, newID)
	if err != nil {
		return err
	}
	outside := func(lines []string, e spaceRenameSystemSpan) []string {
		return append(slices.Clone(lines[:e.from]), lines[e.to:]...)
	}
	want := spaceRenameSystemRoutes(outside(inputLines, inEntry), oldID, newID)
	got := outside(outputLines, outEntry)
	if !slices.Equal(want, got) {
		return fmt.Errorf("could not rename %s in space.yaml without changing a line outside its participant entry and the notification routes", oldID)
	}
	return nil
}

// spaceRenameSystemRoutes rewrites `for: <old>` to `for: <new>` inside the
// top-level `notification_routes:` block, in block and flow rows alike. A route
// scoped to another system, or to none, is left as it is.
func spaceRenameSystemRoutes(lines []string, oldID, newID string) []string {
	forRe := regexp.MustCompile(`(\bfor:\s*)(['"]?)` + regexp.QuoteMeta(oldID) + `(['"]?)(\s*(?:[,}#]|$))`)
	in := false
	for i, l := range lines {
		switch {
		case strings.HasPrefix(l, "notification_routes:"):
			in = true
		case in && l != "" && l[0] != ' ' && l[0] != '\t' && l[0] != '-' && l[0] != '#':
			in = false
		}
		if in {
			lines[i] = forRe.ReplaceAllString(l, "${1}${2}"+newID+"${3}${4}")
		}
	}
	return lines
}

// spaceRenameSystemConsumes rewrites a consumes.yaml's `system:` line from oldID
// to newID by text surgery, and requires the result to read back as the same
// dependencies under the new id.
func spaceRenameSystemConsumes(raw []byte, oldID, newID string) ([]byte, error) {
	before, err := space.ParseConsumes(raw)
	if err != nil {
		return nil, fmt.Errorf("it is unreadable: %w", err)
	}
	systemRe := regexp.MustCompile(`^system:(\s*)(['"]?)` + regexp.QuoteMeta(oldID) + `(['"]?)(\s*(?:#.*)?)$`)
	lines := strings.Split(string(raw), "\n")
	found := false
	for i, l := range lines {
		if m := systemRe.FindStringSubmatch(l); m != nil {
			lines[i] = "system:" + m[1] + m[2] + newID + m[3] + m[4]
			found = true
			break
		}
	}
	if !found {
		return nil, fmt.Errorf("it has no top-level `system: %s` line this verb can edit in place", oldID)
	}
	updated := []byte(strings.Join(lines, "\n"))
	after, err := space.ParseConsumes(updated)
	if err != nil {
		return nil, fmt.Errorf("the edited file does not parse: %w", err)
	}
	if after.System != newID || after.Schema != before.Schema || !reflect.DeepEqual(after.Dependencies, before.Dependencies) {
		return nil, fmt.Errorf("could not rewrite its `system:` without changing another field")
	}
	return updated, nil
}
