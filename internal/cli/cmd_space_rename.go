// `a2a space rename` (devkit-asks-2026-11 P5, XW-devkit-20261130-myj5) and the
// config heal `a2a sync` shares with it. This file's package-level symbols are
// file-private and prefixed spaceRename*, so they cannot collide with the
// other space verbs' helpers.
package cli

import (
	"context"
	"flag"
	"fmt"
	"os"
	"reflect"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/ydnikolaev/a2ahub/internal/cache"
	"github.com/ydnikolaev/a2ahub/internal/fold"
	"github.com/ydnikolaev/a2ahub/internal/host"
	"github.com/ydnikolaev/a2ahub/internal/space"
	"github.com/ydnikolaev/a2ahub/internal/validate"
)

// runRename implements `a2a space rename <new-id> [--space <id>] [--dry-run]
// [--approve]`. Exit codes: 2 = usage; 1 = refused / not wired / write failure;
// 0 = renamed, already renamed, or a dry run.
//
// The space keeps its repository, its artifacts and its events exactly as they
// are: only space.yaml changes (`space:` takes the new id, the old one joins
// `previous_ids`), so no history is rewritten and a draft minted before the
// rename still lands. Every member's config is healed by its own `a2a sync`.
//
// The order follows runLeave: a command that cannot act is refused first, an
// answer that needs no write (already renamed) comes before anything is
// judged, the edit is validated by the manifest engine, and only then is G4
// judged under the tip's mode. `--dry-run` returns before that judgement, so
// it needs no approval in a confirm space.
//
// The write floor (`min_binary_version`) is deliberately NOT raised. `make
// deliver-install` stamps the last DATED release note's version, so a binary reports a
// version below the one a raised floor would name, and the floor would lock out
// every member including the renamer; raising it to this binary's own version
// is CC-085's argument against (spaceUpdateFloor). An older binary is safe: it
// reads and submits by its own config id, nothing compares an envelope's
// `space:` to the manifest, and `doctor` names the fix. It only misses the heal.
func (c *SpaceCommand) runRename(ctx context.Context, args []string, stdio IO) int {
	const usage = "usage: a2a space rename <new-id> [--space <id>] [--dry-run] [--approve]"
	fset := flag.NewFlagSet("space rename", flag.ContinueOnError)
	fset.SetOutput(stdio.Stderr)
	spaceFlag := fset.String("space", "", "the space's current id (defaults to the connected space)")
	dryRun := fset.Bool("dry-run", false, "list everything the rename touches and change nothing")
	approve := fset.Bool("approve", false, "approve the manifest change (G4) this write makes (confirm spaces)")
	positionals, err := parseArgsAnyOrder(fset, args)
	if err != nil {
		return 2
	}
	if len(positionals) != 1 {
		_, _ = fmt.Fprintln(stdio.Stderr, usage)
		return 2
	}
	newID := positionals[0]
	if code := spaceRefuseAddress(stdio, "space rename", newID); code != 0 {
		return code
	}
	if wiredErr := c.spaceUpdateWired(); wiredErr != nil {
		return spaceRefuse(stdio,
			"space rename",
			wiredErr.Error(),
			"register the space with `a2a connect <url-or-path-of-the-space-repository>`, then re-run `a2a space rename "+newID+"`")
	}
	// Refuse by the host's own declaration, never by the shape of its URL. A
	// zero Capabilities declares nothing, which is why the wiring check comes
	// first: an unwired command must not read as a hosted space.
	if !c.Caps.OnThisMachine {
		return spaceRefuse(stdio,
			"space rename "+newID,
			fmt.Sprintf("%s is hosted, not on this machine: its repository name, CODEOWNERS and CI secrets are keyed on the host repository, so changing the id in space.yaml would leave all three pointing at the old one", c.SpaceID),
			"re-create the space under the new id and move the members over (skill onboarding.md, the re-create recipe); only a space on this machine can be renamed in place")
	}
	if code, refused := gateApproveHasNoEffect(stdio, "space rename", *approve, c.Caps.ReviewsWrites); refused {
		return code
	}
	if c.HostCfg.BaseBranch == "" {
		_, _ = fmt.Fprintf(stdio.Stderr, "space rename: %v\n", errMissingHostBaseBranch)
		return 1
	}
	raw, tip, code := c.spaceTipManifest(stdio, "space rename")
	if code != 0 {
		return code
	}
	oldID := tip.Space
	if *spaceFlag != "" && *spaceFlag != c.SpaceID && *spaceFlag != oldID && !tip.HasPreviousSpaceID(*spaceFlag) {
		return spaceUnknown(stdio, "space rename", *spaceFlag, c.SpaceID)
	}

	// Already renamed: answered before anything is judged, and the repository's
	// own config is still caught up, because the land may have succeeded and the
	// heal not (a crash between the two, or a rename made from another clone).
	if oldID == newID {
		if len(tip.PreviousSpaceIDs()) == 0 {
			_, _ = fmt.Fprintf(stdio.Stdout, "space rename: the space is already named %s\n", newID)
			return 0
		}
		if !*dryRun {
			c.spaceRenameHealOwnConfig(stdio, tip.PreviousSpaceIDs(), newID)
		}
		_, _ = fmt.Fprintf(stdio.Stdout, "space rename: already renamed: the space is %s (previously %s)\n", newID, strings.Join(tip.PreviousSpaceIDs(), ", "))
		return 0
	}
	if oldID == "" {
		return spaceRefuse(stdio,
			"space rename "+newID,
			"the connected space's space.yaml names no `space:` id, so there is nothing to rename",
			"repair space.yaml in the space repository, run `a2a sync`, then re-run `a2a space rename "+newID+"`")
	}

	if !spaceSystemIDPattern.MatchString(newID) || newID == string(spaceIDSentinel) {
		return spaceRefuse(stdio,
			"space rename "+newID,
			fmt.Sprintf("%q is not a space id: it is lowercase letters and digits, hyphen-separated, and not the template's own placeholder", newID),
			"choose an id such as `my-space`, then re-run `a2a space rename <new-id>`")
	}
	if tip.HasPreviousSpaceID(newID) {
		return spaceRefuse(stdio,
			"space rename "+newID,
			fmt.Sprintf("%q is one of this space's previous ids (space.yaml `previous_ids`), and renaming back would make one id name two stages of one history", newID),
			"choose an id this space has not carried; a previous id keeps resolving to the space on its own")
	}
	cfg, cfgErr := c.spaceRenameLoadConfig()
	if cfgErr != nil {
		return spaceRefuse(stdio,
			"space rename "+newID+": read this project's config",
			cfgErr.Error(),
			"repair "+c.ProjectConfigPath+", then re-run `a2a space rename "+newID+"`")
	}
	for _, ref := range cfg.Spaces {
		if ref.ID == newID {
			return spaceRefuse(stdio,
				"space rename "+newID,
				fmt.Sprintf("this project already has a connected space named %q", newID),
				"choose an id no connected space uses (`a2a doctor` lists them), then re-run `a2a space rename <new-id>`")
		}
	}

	candidate, editErr := spaceRenameManifest(raw, newID)
	if editErr != nil {
		return spaceRefuse(stdio,
			"space rename "+newID,
			editErr.Error(),
			"report the manifest's shape with `a2a feedback new` — this verb edits the top-level `space:` line and appends to a block or one-line `previous_ids` list, and nothing else")
	}
	if c.Engine == nil {
		_, _ = fmt.Fprintln(stdio.Stderr, "space rename: not wired (no manifest validator) — this build cannot validate the edited space.yaml")
		return 1
	}
	res, validateErr := c.Engine.ValidateManifest(candidate)
	if validateErr != nil {
		return spaceRefuse(stdio,
			"space rename: validate the edited space.yaml",
			fmt.Sprintf("the manifest validator itself failed: %v", validateErr),
			"the validator and schema are embedded in this binary, so this is a build defect — run `a2a update` to install a release build and re-run `a2a space rename "+newID+"`; if it persists, report it with `a2a feedback new`")
	}
	if !res.Valid {
		for _, v := range res.Violations {
			spaceRefuse(stdio, "space rename "+newID, v.Code+": "+spaceRenameViolationText(v),
				"fix the value named above in the space repository's space.yaml (a rename adds nothing but `space:` and `previous_ids`), then re-run `a2a space rename "+newID+"`")
		}
		return 1
	}

	if *dryRun {
		c.spaceRenameDryRun(stdio, tip, oldID, newID, cfg)
		return 0
	}

	approvedGates, gateCode, refused := gateJudgeWrite(stdio, "space rename", tip.EffectiveGates(c.Caps.ReviewsWrites), []string{spaceGateManifest}, *approve)
	if refused {
		return gateCode
	}
	commitMsg := "a2a(space-rename): rename " + oldID + " to " + newID
	result, submitErr := c.Funnel.Submit(ctx, space.SubmitRequest{
		RepoDir: c.MirrorDir,
		System:  c.OwnSystem,
		Verb:    "space-rename",
		// Keyed by BOTH ids: the funnel resumes an open PR of the same branch, and a
		// leftover `rename foo` PR must never be resumed (and landed) by a later
		// `rename bar`. Same shape as rename-system's key.
		ArtifactID:               "rename-" + oldID + "-to-" + newID,
		Files:                    []space.FileWrite{{Path: "space.yaml", Content: candidate}},
		CommitMessage:            commitMsg,
		CommitAuthorName:         c.HostCfg.CommitAuthorName,
		CommitAuthorEmail:        c.HostCfg.CommitAuthorEmail,
		RemoteURL:                c.HostCfg.RemoteURL,
		Repo:                     c.HostCfg.Repo,
		BaseBranch:               c.HostCfg.BaseBranch,
		PRTitle:                  commitMsg,
		PRBody:                   "a2a space rename: this space's id becomes `" + newID + "`; `" + oldID + "` is kept in `previous_ids` so it still resolves. No artifact or event is rewritten.\n",
		Credential:               c.HostCfg.Credential,
		MinBinaryVersion:         tip.MinBinaryVersion,
		AllowSpaceInfrastructure: true,
		ApprovedGates:            approvedGates,
	})
	if submitErr != nil {
		return spaceRefuse(stdio,
			"space rename: submit the rename of "+oldID,
			submitErr.Error(),
			"fix the cause named above (`a2a doctor` checks the credential and the connected space), then re-run `a2a space rename "+newID+"` — it is safe to repeat")
	}
	if result.State == space.WriteStateAlreadyOpen || result.State == space.WriteStateAlreadyMerged {
		_, _ = fmt.Fprintf(stdio.Stdout, "space rename: already submitted (PR %s, %s)\n", result.PRURL, result.State)
		return 0
	}
	if result.State != space.WriteStateMerged {
		// The config follows the space, and the space has not changed yet: a
		// pending or unconfirmed write may still be refused or reverted, and a
		// config already on the new id would then name a space that never
		// became it. `a2a sync` repeats the heal once the rename is on main.
		_, _ = fmt.Fprintf(stdio.Stdout, "space rename: %s -> %s submitted, not merged yet (state %s, PR %s); %s is left as it is — run `a2a sync` once the PR has merged\n", oldID, newID, result.State, result.PRURL, c.ProjectConfigPath)
		return 0
	}
	_, _ = fmt.Fprintf(stdio.Stdout, "space rename: %s renamed to %s (space.yaml `space:` updated, %s kept in `previous_ids`; no artifact or event was rewritten)\n", oldID, newID, oldID)
	c.spaceRenameHealOwnConfig(stdio, []string{oldID}, newID)
	_, _ = fmt.Fprintf(stdio.Stdout, "space rename: every other member runs `a2a sync` once in its own repository; until then its config still says %s, which keeps resolving to this space\n", oldID)
	return 0
}

// spaceRenameViolationText is one violation's message, with the path that names
// the field when it has one.
func spaceRenameViolationText(v validate.Violation) string {
	if v.Path == "" {
		return v.Message
	}
	return v.Path + ": " + v.Message
}

// spaceRenameLoadConfig reads this project's config. A command wired without a
// config path has no connected refs to collide with, and reads as empty.
func (c *SpaceCommand) spaceRenameLoadConfig() (space.ProjectConfig, error) {
	if c.ProjectConfigPath == "" {
		return space.ProjectConfig{}, nil
	}
	return space.LoadProjectConfig(c.ProjectConfigPath)
}

// spaceRenameHealOwnConfig brings this repository's own config entry up to the
// rename the space has just landed (or had already landed): the same heal `a2a
// sync` runs on every member. A failure here is reported but never undoes the
// rename, which is already on the space; `a2a sync` repeats the heal.
func (c *SpaceCommand) spaceRenameHealOwnConfig(stdio IO, previous []string, newID string) {
	if c.ProjectConfigPath == "" {
		return
	}
	cfg, err := space.LoadProjectConfig(c.ProjectConfigPath)
	if err != nil {
		spaceRefuse(stdio, "space rename: update this project's config after the rename landed",
			fmt.Sprintf("the rename is on the space, but %s could not be read: %v", c.ProjectConfigPath, err),
			"run `a2a sync`, which repeats the config update")
		return
	}
	var machine space.MachineConfig
	if c.MachineConfigPath != "" {
		machine, _ = space.LoadMachineConfig(c.MachineConfigPath) // reason: the machine config is optional; its absence is the zero value
	}
	healer := spaceRenameHealer{configPath: c.ProjectConfigPath, cacheDir: c.CacheDir, machine: machine, writeFile: c.writeFile}
	for _, old := range previous {
		healed, err := healer.heal(&cfg, old, newID)
		if err != nil {
			spaceRefuse(stdio, "space rename: update this project's config after the rename landed",
				fmt.Sprintf("the rename is on the space, but writing %s failed: %v", c.ProjectConfigPath, err),
				"run `a2a sync`, which repeats the config update")
			return
		}
		if healed {
			_, _ = fmt.Fprintf(stdio.Stdout, "space rename: %s now names the space %q (mirror and pending writes kept)\n", c.ProjectConfigPath, newID)
			return
		}
	}
}

// spaceRenameDryRun prints everything a rename touches and changes nothing: the
// ids, the participants, the one file the write changes, what stays put, this
// repository's config entry, the id-keyed credentials found on this machine, and
// the step each member takes.
func (c *SpaceCommand) spaceRenameDryRun(stdio IO, tip space.Manifest, oldID, newID string, cfg space.ProjectConfig) {
	out := func(format string, args ...any) {
		_, _ = fmt.Fprintf(stdio.Stdout, "space rename: "+format+"\n", args...)
	}
	out("dry run — %s -> %s; nothing is written, landed or approved", oldID, newID)
	out("participants (%d):", len(tip.Participants))
	for _, p := range tip.Participants {
		out("  %s  section %s  %s", p.System, p.Section, spaceRenameStatusWord(p.Status))
	}
	out("file changed: space.yaml — the `space:` line becomes %s, and %s joins `previous_ids`", newID, oldID)
	out("not changed: artifacts, events, and the repository itself (%s)", host.RedactURL(c.HostCfg.RemoteURL))
	if c.ProjectConfigPath != "" {
		for _, ref := range cfg.Spaces {
			if ref.ID == oldID || ref.ID == c.SpaceID {
				out("this repository: %s — the entry for %s becomes %s; its mirror location is kept", c.ProjectConfigPath, ref.ID, newID)
			}
		}
	}
	credentials := c.spaceRenameCredentialNotes(oldID)
	if len(credentials) == 0 {
		out("id-keyed credentials: none found for %s on this machine", oldID)
	}
	for _, note := range credentials {
		out("id-keyed credentials: %s", note)
	}
	for _, p := range tip.Participants {
		if p.Status == fold.MembershipMember {
			out("next for %s: `a2a sync` in its repository (until then its config still says %s, which keeps resolving to this space)", p.System, oldID)
		}
	}
	out("to apply: a2a space rename %s --approve", newID)
}

// spaceRenameStatusWord is a participant's membership as the dry run words it.
func spaceRenameStatusWord(s fold.MembershipStatus) string {
	switch s {
	case fold.MembershipMember:
		return "active"
	case fold.MembershipLeft:
		return "left"
	default:
		return "unknown status"
	}
}

// spaceRenameCredentialNotes names the credentials keyed by the old id — the
// entry in the machine config and the environment variable — and never reads a
// value out of either: a rename does not move them, so the operator needs to
// know which exist. A local space needs neither, which is why they are listed
// rather than re-keyed.
func (c *SpaceCommand) spaceRenameCredentialNotes(oldID string) []string {
	var notes []string
	if c.MachineConfigPath != "" {
		if machine, err := space.LoadMachineConfig(c.MachineConfigPath); err == nil {
			if _, ok := machine.Credentials[oldID]; ok {
				notes = append(notes, fmt.Sprintf("credentials[%s] in %s is keyed by the old id and is not moved", oldID, c.MachineConfigPath))
			}
		}
	}
	if c.LookupEnv != nil {
		name := space.CredentialEnvVar(oldID)
		if _, set := c.LookupEnv(name); set {
			notes = append(notes, fmt.Sprintf("%s is set in this environment and is keyed by the old id (value not shown)", name))
		}
	}
	return notes
}

// spaceRenameManifest applies the rename to raw space.yaml by text surgery,
// never a marshal round trip (the manifest is the space's own file; re-encoding
// it would drop the template's comments and key order): `space:` takes newID
// through spaceSetManifestKey and the old id is appended to `previous_ids`. The
// result must read back with the new id, the old id added to the list, and every
// other field unchanged (the spaceMarkParticipantLeft discipline).
func spaceRenameManifest(raw []byte, newID string) ([]byte, error) {
	before, err := space.ParseManifest(raw)
	if err != nil {
		return nil, fmt.Errorf("space.yaml is unreadable: %w", err)
	}
	if before.PreviousIDs != nil {
		if _, isList := before.PreviousIDs.([]any); !isList {
			return nil, fmt.Errorf("space.yaml's `previous_ids:` is not a list, so this verb cannot add to it")
		}
	}
	renamed, err := spaceSetManifestKey(raw, "space", newID)
	if err != nil {
		return nil, err
	}
	updated, err := spaceAddPreviousID(renamed, before.Space)
	if err != nil {
		return nil, err
	}
	after, err := space.ParseManifest(updated)
	if err != nil {
		return nil, fmt.Errorf("the edited space.yaml does not parse: %w", err)
	}
	wantPrevious := append(before.PreviousSpaceIDs(), before.Space)
	if after.Space != newID || !reflect.DeepEqual(after.PreviousSpaceIDs(), wantPrevious) {
		return nil, fmt.Errorf("could not rename the space in space.yaml in place")
	}
	// Everything but the two keys the verb owns reads back unchanged.
	same, other := before, after
	same.Space, other.Space = "", ""
	same.PreviousIDs, other.PreviousIDs = nil, nil
	same.Raw, other.Raw = nil, nil
	if !reflect.DeepEqual(same, other) {
		return nil, fmt.Errorf("could not rename the space in space.yaml without changing another field")
	}
	return updated, nil
}

// spaceAddPreviousID appends id to the top-level `previous_ids` list by text
// surgery: a block list gets one more item, an empty or one-line `[...]` list
// is extended in place, and an absent key is added as a last block list. Any
// other form (an alias, an anchor, a scalar) is refused rather than guessed at.
func spaceAddPreviousID(raw []byte, id string) ([]byte, error) {
	lines := strings.Split(string(raw), "\n")
	const prefix = "previous_ids:"
	at := -1
	for i, l := range lines {
		if strings.HasPrefix(l, prefix) {
			at = i
			break
		}
	}
	if at < 0 {
		if n := len(lines); n > 0 && lines[n-1] == "" {
			lines = lines[:n-1]
		}
		lines = append(lines, prefix, "  - "+id, "")
		return []byte(strings.Join(lines, "\n")), nil
	}
	rest := strings.TrimPrefix(lines[at], prefix)
	body, comment := rest, ""
	if i := strings.Index(rest, "#"); i >= 0 {
		body, comment = rest[:i], rest[i:]
	}
	body = strings.TrimSpace(body)
	switch {
	case body == "":
		indent, last := "  ", at
		firstItem := true
		for i := at + 1; i < len(lines); i++ {
			l := lines[i]
			trimmed := strings.TrimSpace(l)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
			isItem := strings.HasPrefix(trimmed, "- ") || trimmed == "-"
			if !isItem && l[0] != ' ' && l[0] != '\t' {
				break
			}
			if isItem && firstItem {
				indent = l[:len(l)-len(strings.TrimLeft(l, " \t"))]
				firstItem = false
			}
			last = i
		}
		out := append([]string{}, lines[:last+1]...)
		out = append(out, indent+"- "+id)
		out = append(out, lines[last+1:]...)
		lines = out
	case strings.HasPrefix(body, "[") && strings.HasSuffix(body, "]"):
		inner := strings.TrimSpace(body[1 : len(body)-1])
		item := id
		if inner != "" {
			item = inner + ", " + id
		}
		lines[at] = prefix + " [" + item + "]"
		if comment != "" {
			lines[at] += " " + comment
		}
	default:
		return nil, fmt.Errorf("space.yaml's `previous_ids:` is %q, a form this verb cannot add to in place", body)
	}
	return []byte(strings.Join(lines, "\n")), nil
}

// spaceRenameWanted decides whether a connected ref's config id is a stale name
// of the space its mirror now declares, and so may be healed: the manifest's id
// differs from the config's, the config id is one of the manifest's previous
// ids, and no other connected ref already holds the new id. Any other mismatch
// stays `a2a connect`'s job — it asserts a repo_url match this heal does not
// need, and this heal's previous-id requirement is the stricter evidence.
func spaceRenameWanted(cfg space.ProjectConfig, idx int, manifest space.Manifest) bool {
	ref := cfg.Spaces[idx]
	if manifest.Space == "" || manifest.Space == ref.ID || !manifest.HasPreviousSpaceID(ref.ID) {
		return false
	}
	if space.CheckMirrorKey("id", manifest.Space) != nil {
		return false
	}
	for i, other := range cfg.Spaces {
		if i != idx && other.ID == manifest.Space {
			return false
		}
	}
	return true
}

// spaceRenameHealer carries the paths and seam a heal writes through. It is the
// ONE heal: `a2a space rename` runs it for the repository that made the rename,
// and `a2a sync` runs it for every other member.
type spaceRenameHealer struct {
	configPath string
	cacheDir   string
	// machine decides whether pinning the mirror location keeps the mirror
	// where it is (a machine mirror_root changes what a location resolves to).
	machine   space.MachineConfig
	writeFile func(path string, data []byte, perm os.FileMode) error
}

// heal renames the config entry oldID to newID in cfg and on disk. It reports
// false, with no error, when there is nothing to do: no entry named oldID (an
// earlier heal already ran — which is what makes a second sync a no-op), or
// another entry already holding newID.
//
// One config write sets the new id and, when the entry carried no
// `mirror_location`, pins it to the OLD id: without that,
// space.ResolveMirrorLocation falls back to `mirrors/<id>`, the mirror directory
// would move to a name that does not exist, and the space would silently
// re-clone. The cache is carried over BEFORE the config changes: the pending
// markers are copied to the new id first (never deleted until the copy is
// there), so a failure part-way leaves the config still naming the old id and a
// re-run repeats the work; the old id's markers and read projection are removed
// only after the config write succeeded. The projection is disposable (D-001).
func (h spaceRenameHealer) heal(cfg *space.ProjectConfig, oldID, newID string) (bool, error) {
	idx := -1
	for i, ref := range cfg.Spaces {
		if ref.ID == newID {
			return false, nil
		}
		if ref.ID == oldID {
			idx = i
		}
	}
	if idx < 0 {
		return false, nil
	}
	if err := space.CheckMirrorKey("id", newID); err != nil {
		return false, err
	}
	moved, err := h.copyPendingMarkers(oldID, newID)
	if err != nil {
		return false, err
	}
	healed := *cfg
	healed.Spaces = append([]space.Ref(nil), cfg.Spaces...)
	healed.Spaces[idx].ID = newID
	// Record the old id on the entry: it is what the old id resolves through
	// from now on (space.RecordedPreviousIDs), a claim this machine verified
	// against the space's own manifest rather than one read live from a mirror.
	healed.Spaces[idx].PreviousIDs = append([]string(nil), cfg.Spaces[idx].PreviousIDs...)
	if !slices.Contains(healed.Spaces[idx].PreviousIDs, oldID) {
		healed.Spaces[idx].PreviousIDs = append(healed.Spaces[idx].PreviousIDs, oldID)
	}
	if healed.Spaces[idx].MirrorLocation == "" {
		// Pin only when the pin resolves to the directory the mirror is in now.
		// Under a machine mirror_root an empty location still means the
		// project-relative default while a set one means <mirror_root>/<loc>, so
		// there the pin would MOVE the mirror; leave it unpinned and the next
		// fetch re-clones it (a mirror is disposable, D-001).
		before := space.ResolveMirrorLocation(".", cfg.Spaces[idx], h.machine)
		pinned := healed.Spaces[idx]
		pinned.MirrorLocation = oldID
		if space.ResolveMirrorLocation(".", pinned, h.machine) == before {
			healed.Spaces[idx].MirrorLocation = oldID
		}
	}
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
	h.retireOldCache(oldID, moved)
	return true, nil
}

// copyPendingMarkers writes each of oldID's pending markers under newID unless
// newID already holds one for that artifact, and returns the artifacts it
// handled. A marker is the only record that a submitted write is still waiting
// to merge, so none is dropped.
func (h spaceRenameHealer) copyPendingMarkers(oldID, newID string) ([]string, error) {
	if h.cacheDir == "" {
		return nil, nil
	}
	markers, err := cache.ReadMarkers(h.cacheDir, oldID)
	if err != nil {
		return nil, fmt.Errorf("cannot read the pending writes of %s: %w", oldID, err)
	}
	moved := make([]string, 0, len(markers))
	for _, marker := range markers {
		if _, readErr := cache.ReadMarker(h.cacheDir, newID, marker.ArtifactID); readErr == nil {
			moved = append(moved, marker.ArtifactID)
			continue
		}
		if err := cache.WriteMarker(h.cacheDir, newID, marker); err != nil {
			return nil, fmt.Errorf("cannot carry the pending write %s over to %s: %w", marker.ArtifactID, newID, err)
		}
		moved = append(moved, marker.ArtifactID)
	}
	sort.Strings(moved)
	return moved, nil
}

// retireOldCache removes what the old id left behind once the config names the
// new one: the markers copyPendingMarkers carried over, and the old id's read
// projection. Both are best-effort and disposable — a leftover only costs disk,
// and the next read rebuilds the projection.
func (h spaceRenameHealer) retireOldCache(oldID string, moved []string) {
	if h.cacheDir == "" {
		return
	}
	for _, artifactID := range moved {
		_ = cache.RemoveMarker(h.cacheDir, oldID, artifactID) // reason: best-effort cleanup of a copied marker; a leftover is only disk
	}
	// The projection's file name is cache's own rule (RemoveSpaceProjection), so a
	// hashed id is found too. A failure is left: it is rebuilt on demand.
	_ = cache.RemoveSpaceProjection(h.cacheDir, oldID) // reason: best-effort, disposable read projection (D-001)
}
