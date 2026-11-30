package space

import (
	"context"
	"fmt"
	"slices"
)

// resolveWriterPreviousIDs is the one producer of SubmitRequest.WriterPreviousIDs:
// the previous ids the writer's participant owns in the space.yaml at the TIP
// the write is based on (the prepared base commit, else origin/<base>). Never
// config, never a flag — a renamed system's reach is whatever the G4-gated
// manifest says it is, so no caller can widen it by passing a list.
//
// The manifest is read only when the answer can change the verdict, so every
// write that stays in its own section keeps its digest, its journal and its
// cost:
//
//   - a caller that names previous ids has them checked: each must be one the
//     tip manifest lists for the writer (OwnedPreviousIDs), else the write is
//     refused. A request naming an id the manifest does not list cannot write
//     there, and an unreadable manifest is not a pass.
//   - a caller that names none and writes only inside its own section (or the
//     infrastructure paths it opted into) needs nothing.
//   - a caller that names none and writes outside its own section is given the
//     writer's owned previous ids, which is how a renamed system writes a new
//     version under the section it published in. If the manifest cannot be read
//     the write is refused with the read error: an empty set could only narrow
//     what the writer may touch, but then the refusal would not say why.
func resolveWriterPreviousIDs(ctx context.Context, candidate SubmitRequest, preparation PreparationContext, mutations []Mutation) ([]string, error) {
	supplied := candidate.WriterPreviousIDs
	if len(supplied) == 0 {
		outside := false
		for _, mutation := range mutations {
			if !sectionOK(candidate.System, nil, mutation.Path) && (!candidate.AllowSpaceInfrastructure || !spaceInfraOK(mutation.Path)) {
				outside = true
				break
			}
		}
		if !outside {
			return nil, nil
		}
	}
	owned, readErr := tipOwnedPreviousIDs(ctx, candidate, preparation)
	if len(supplied) == 0 {
		// The write leaves its own section, so only the writer's previous ids could
		// make it legal. A manifest that could not be read is refused by name here —
		// the section guard that follows would also refuse the path, but as "outside
		// the section", which hides why a renamed system's own section was not found.
		if readErr != nil {
			// ErrWrongSection stays in the chain: it is the class this write was refused
			// under before the manifest read was named, so a caller branching on it is unchanged.
			return nil, fmt.Errorf("%w: %w: the write leaves %q's own section and the space manifest could not be read to find the section ids it owns: %w", ErrWrongSection, ErrPreparedInvalid, candidate.System, readErr)
		}
		return owned, nil
	}
	if err := readErr; err != nil {
		return nil, fmt.Errorf("%w: cannot confirm the writer's previous ids against the space manifest: %w", ErrPreparedInvalid, err)
	}
	for _, id := range supplied {
		if !slices.Contains(owned, id) {
			return nil, fmt.Errorf("%w: the space manifest does not list %q as a previous id of %q", ErrPreparedInvalid, id, candidate.System)
		}
	}
	return supplied, nil
}

// tipOwnedPreviousIDs reads space.yaml at the write's base and returns the ids
// the writer's participant owns there.
func tipOwnedPreviousIDs(ctx context.Context, candidate SubmitRequest, preparation PreparationContext) ([]string, error) {
	if candidate.RepoDir == "" {
		return nil, fmt.Errorf("no mirror to read the space manifest from")
	}
	base := preparation.BaseCommitSHA
	if base == "" {
		branch := resolvedBaseBranch(candidate)
		if branch == "" {
			return nil, ErrMissingBaseBranch
		}
		base = "origin/" + branch
	}
	file, err := contractGitReadPath(ctx, candidate.RepoDir, base, "space.yaml", maxConfigBytes)
	if err != nil {
		return nil, err
	}
	manifest, err := ParseManifest(file.Raw)
	if err != nil {
		return nil, err
	}
	return manifest.OwnedPreviousIDs(candidate.System), nil
}

// ownedPreviousIDsAt reads space.yaml at rev of the repository checked out at
// repoDir and returns the previous ids system owns there. It is how the
// contract-publication readers learn which id systems a writer may publish
// under, from the manifest at the commit they are judging and never from config.
func ownedPreviousIDsAt(ctx context.Context, repoDir, rev, system string) ([]string, error) {
	file, err := contractGitReadPath(ctx, repoDir, rev, "space.yaml", maxConfigBytes)
	if err != nil {
		return nil, err
	}
	manifest, err := ParseManifest(file.Raw)
	if err != nil {
		return nil, err
	}
	return manifest.OwnedPreviousIDs(system), nil
}
