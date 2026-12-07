package space

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

// TreeBlob is one regular file read from a commit's tree.
type TreeBlob struct {
	// Path is the repository-relative path, forward slashes.
	Path string
	// Raw is the blob's bytes.
	Raw []byte
}

// ReadTreeBlobs returns the blob of every file under commit whose path selected
// reports true, in sorted path order.
//
// It costs two git processes however many files are selected: one `ls-tree -r`
// that carries each entry's mode and object id, and one long-lived
// `cat-file --batch` that answers every blob (contractGitBatchReader). A
// per-path `git show` costs a process per file, which is what made a local
// land's lifecycle check take ~12 ms per event document in the merge-base
// history (federation-2026-12 P8).
//
// Every blob is bounded by maxBlobBytes, checked from the batch header before
// the body is read. A selected path that is not a regular file (a symlink, a
// submodule) is an error naming the path, never a silent skip: it could not be
// read as the document its path claims to be. A path selected returns false for
// is never read, whatever its type.
func ReadTreeBlobs(ctx context.Context, repoDir, commit string, selected func(path string) bool, maxBlobBytes int) (blobs []TreeBlob, err error) {
	if commit == "" || strings.HasPrefix(commit, "-") || strings.ContainsAny(commit, "\x00\r\n") {
		return nil, fmt.Errorf("%w: invalid commit reference", ErrContractObjectUnavailable)
	}
	entries, err := contractGitListTree(ctx, repoDir, commit, true)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("%w: list tree %s: %w", ErrContractObjectUnavailable, commit, err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })

	reader := newContractGitBatchReader(ctx, repoDir)
	defer closeContractGitBatchReader(reader, &err)

	chosen := make([]contractGitTreeEntry, 0, len(entries))
	for _, entry := range entries {
		if selected(entry.Path) {
			chosen = append(chosen, entry)
		}
	}
	raws, err := reader.readBlobs(ctx, chosen, maxBlobBytes)
	if err != nil {
		return nil, err
	}
	blobs = make([]TreeBlob, len(chosen))
	for i, entry := range chosen {
		blobs[i] = TreeBlob{Path: entry.Path, Raw: raws[i]}
	}
	return blobs, nil
}
