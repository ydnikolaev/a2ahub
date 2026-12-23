package main

import (
	"fmt"
	"strings"

	"github.com/ydnikolaev/a2ahub/internal/cache"
	"github.com/ydnikolaev/a2ahub/internal/cli"
	"github.com/ydnikolaev/a2ahub/internal/space"
)

// spacesHolding asks every connected space the one per-mirror question holds,
// for id. A mirror that cannot be judged is an error, never a "does not hold
// it" (anti-pattern 22).
func spacesHolding(refs []space.Ref, id string, holds func(space.Ref) (bool, error)) ([]space.Ref, error) {
	var found []space.Ref
	for _, ref := range refs {
		ok, err := holds(ref)
		if err != nil {
			return nil, fmt.Errorf("cannot judge space %q for %s: %w", ref.ID, id, err)
		}
		if ok {
			found = append(found, ref)
		}
	}
	return found, nil
}

// contractHolderSpace is resolveTargetSpaceRef's answer for a contract id:
// the one connected space whose mirror holds its descriptor. None is the miss
// every other id family reports (REF-025, so a caller refreshes on it);
// several refuse, because a lifecycle verb has no way to be told which.
func contractHolderSpace(cfg space.ProjectConfig, mirrorDir func(space.Ref) string, id string) (space.Ref, error) {
	found, err := spacesHolding(cfg.Spaces, id, func(ref space.Ref) (bool, error) {
		return cli.MirrorHoldsContract(mirrorDir(ref), id)
	})
	switch {
	case err != nil:
		return space.Ref{}, err
	case len(found) == 1:
		return found[0], nil
	case len(found) > 1:
		names := connectedSpaceIDs(space.ProjectConfig{Spaces: found})
		return space.Ref{}, fmt.Errorf("%s is published in %d connected spaces (%s), so this command cannot tell which one you mean", id, len(found), strings.Join(names, ", "))
	}
	return space.Ref{}, &cache.ArtifactSpaceNotFoundError{ID: id, Searched: connectedSpaceIDs(cfg)}
}
