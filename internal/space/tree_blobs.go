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
	// Raw is the blob's bytes. It is valid for the duration of the visit call
	// that receives it; a caller that keeps it past that call owns the cost.
	Raw []byte
}

// maxTreeBlobsListingBytes is the ceiling of the whole-tree `ls-tree -r` that
// VisitTreeBlobs reads. Each record carries the entry's mode, type and object
// id, `<mode> blob <40-hex>\t<path>\0`: 54 bytes plus the path, about 103 for
// a typical event path. The live devkit space measured 3,561 entries in
// 366,505 bytes. The 1 MiB maxContractGitListingBytes, sized for the bounded
// subtrees every other caller lists, would therefore refuse a whole tree at
// ~10,200 entries and fail every land with ErrContractObjectUnavailable.
// 64 MiB supports roughly 650,000 entries, and a refusal past it is still the
// bounded ErrContractBoundedResult, never a silently shorter tree.
const maxTreeBlobsListingBytes = 64 << 20

// treeBlobsBatch is how many blobs VisitTreeBlobs reads before it hands them
// to the visitor and drops them: at most this many blobs of maxBlobBytes are in
// memory at once, however large the tree. It is half of contractBatchWindow, as
// contractPublishIndexBatch is.
const treeBlobsBatch = contractBatchWindow / 2

// VisitTreeBlobs calls visit with the blob of every file under commit whose
// path selected reports true, in sorted path order, and returns the first error
// visit returns.
//
// It costs two git processes however many files are selected: one `ls-tree -r`
// that carries each entry's mode and object id, and one long-lived
// `cat-file --batch` that answers every blob (contractGitBatchReader). A
// per-path `git show` costs a process per file, which is what made a local
// land's lifecycle check take ~12 ms per event document in the merge-base
// history (federation-2026-12 P8).
//
// Blobs are read treeBlobsBatch at a time and each batch is visited before the
// next is read, so memory in flight is bounded by treeBlobsBatch*maxBlobBytes
// rather than by the size of the history. A visit must not retain blob.Raw
// unless it means to pay for it.
//
// Every blob is bounded by maxBlobBytes, checked from the batch header before
// the body is read. A selected path that is not a regular file (a symlink, a
// submodule) is an error naming the path, never a silent skip: it could not be
// read as the document its path claims to be. A path selected returns false for
// is never read, whatever its type. Because blobs are visited as they are read,
// visit may already have run for the paths before one that cannot be read; the
// call's error is then that path's, and the visits so far carry no verdict.
func VisitTreeBlobs(ctx context.Context, repoDir, commit string, selected func(path string) bool, maxBlobBytes int, visit func(TreeBlob) error) (err error) {
	if commit == "" || strings.HasPrefix(commit, "-") || strings.ContainsAny(commit, "\x00\r\n") {
		return fmt.Errorf("%w: invalid commit reference", ErrContractObjectUnavailable)
	}
	entries, err := contractGitListTreeBounded(ctx, repoDir, commit, true, maxTreeBlobsListingBytes)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return fmt.Errorf("%w: list tree %s: %w", ErrContractObjectUnavailable, commit, err)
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
	for from := 0; from < len(chosen); from += treeBlobsBatch {
		batch := chosen[from:min(from+treeBlobsBatch, len(chosen))]
		raws, err := reader.readBlobs(ctx, batch, maxBlobBytes)
		if err != nil {
			return err
		}
		for i, entry := range batch {
			if err := visit(TreeBlob{Path: entry.Path, Raw: raws[i]}); err != nil {
				return err
			}
		}
	}
	return nil
}
