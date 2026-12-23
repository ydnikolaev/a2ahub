package cli

import (
	"encoding/json"
	"fmt"
	"io/fs"

	"github.com/ydnikolaev/a2ahub/internal/surface"
	"github.com/ydnikolaev/a2ahub/internal/version"
)

// SkillNotice returns the one-line advisory for a repository whose copy of the
// skill differs from the tree this binary carries, or "" when there is nothing
// to advise. skillDir is the recorded copy; empty looks at surface.OldCopyDir,
// so a repository that still holds an earlier install's copy keeps being told to
// run `a2a skill install`, which moves it. The machine's own folder needs no
// notice: every verb refreshes it.
//
// It compares the tree rather than the stamp: a local build (D-040) keeps the
// last release's version while its skill moves, and a stamp several releases
// old over an unchanged skill owes nothing. The version inside SKILL.md is that
// stamp too, so the tree is loaded with it.
//
// Advisory only, so every "cannot judge" is silent and stays doctor's to name:
// no install, a tree a2ahub does not own, a stamp or binary with no comparable
// version, a stamp newer than this binary (installing would move it backwards),
// or a file that cannot be read.
func SkillNotice(files fs.FS, projectRoot, skillDir, binaryVersion string) string {
	if skillDir == "" {
		skillDir = surface.OldCopyDir
	}
	state, err := surface.Inspect(projectRoot, skillDir)
	if err != nil || !state.Owned {
		return ""
	}
	match := doctorSkillManualVersionPattern.FindStringSubmatch(state.Provenance)
	if match == nil {
		return ""
	}
	if newer, err := version.OlderThan(binaryVersion, match[1]); err != nil || newer {
		return ""
	}
	diff, err := skillTreeDiff(files, match[1], projectRoot, skillDir)
	if err != nil || diff.Undecidable != "" || diff.Count() == 0 {
		return ""
	}
	return fmt.Sprintf("the a2a skill at %s differs from what this binary carries (%d file(s)) — run `a2a skill install` and commit it; a long-running `a2a mcp` needs a restart first", skillDir, diff.Count())
}

// skillTreeDiff compares the installed tree at rel under root with the embedded
// one as an install of version stamp would have written it.
func skillTreeDiff(files fs.FS, stamp, root, rel string) (surface.TreeDiff, error) {
	tree, err := surface.LoadTree(files, stamp)
	if err != nil {
		return surface.TreeDiff{}, err
	}
	return surface.Compare(root, rel, tree)
}

// WriteSkillAdvisory renders SkillNotice's sentence on stderr, on the same
// terms as WriteUpdateAdvisory: nothing when there is nothing to say, one JSON
// object when the verb was asked for JSON.
func WriteSkillAdvisory(stdio IO, sentence string, jsonOut bool) {
	if sentence == "" {
		return
	}
	if jsonOut {
		_ = json.NewEncoder(stdio.Stderr).Encode(struct {
			SkillNotice string `json:"skill_notice"`
		}{sentence})
		return
	}
	_, _ = fmt.Fprintf(stdio.Stderr, "note: %s\n", sentence)
}
