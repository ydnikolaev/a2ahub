package space

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// treeBlobsRepo commits a tree whose files are written out of path order, and
// returns the repository and the HEAD commit.
func treeBlobsRepo(t *testing.T, files map[string]string) (repo, head string) {
	t.Helper()
	repo = newContractHistoryRepo(t)
	for rel, body := range files {
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	contractTestGit(t, repo, "add", ".")
	contractTestGit(t, repo, "commit", "-q", "-m", "fixture")
	return repo, strings.TrimSpace(contractTestGitOutput(t, repo, "rev-parse", "HEAD"))
}

// collectTreeBlobs is VisitTreeBlobs with every blob kept, for the tests that
// compare the whole read. A refused read returns no blobs.
func collectTreeBlobs(ctx context.Context, repoDir, commit string, selected func(string) bool, maxBlobBytes int) ([]TreeBlob, error) {
	var blobs []TreeBlob
	err := VisitTreeBlobs(ctx, repoDir, commit, selected, maxBlobBytes, func(blob TreeBlob) error {
		blobs = append(blobs, blob)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return blobs, nil
}

func isYAMLEvent(path string) bool {
	return strings.Contains(path, "/events/") && strings.HasSuffix(path, ".yaml")
}

// The selected blobs come back in sorted path order with their own bytes, and
// the whole read costs two processes (one ls-tree, one cat-file --batch) no
// matter how many files are selected.
func TestVisitTreeBlobsReturnsSelectedBlobsInPathOrderForTwoSpawns(t *testing.T) {
	t.Parallel()
	files := map[string]string{"space.yaml": "space: loop\n", "axon/exchanges/X.md": "doc\n"}
	var wantPaths []string
	for _, system := range []string{"gamma", "axon", "beta"} {
		for i := 0; i < 10; i++ {
			rel := fmt.Sprintf("%s/events/2026/E%02d.yaml", system, i)
			files[rel] = "body of " + rel + "\n"
		}
	}
	for _, system := range []string{"axon", "beta", "gamma"} {
		for i := 0; i < 10; i++ {
			wantPaths = append(wantPaths, fmt.Sprintf("%s/events/2026/E%02d.yaml", system, i))
		}
	}
	repo, head := treeBlobsRepo(t, files)

	ctx, spawns := withContractGitSpawnCounter(t.Context())
	blobs, err := collectTreeBlobs(ctx, repo, head, isYAMLEvent, 1024)
	if err != nil {
		t.Fatalf("VisitTreeBlobs: %v", err)
	}
	var gotPaths []string
	for _, blob := range blobs {
		gotPaths = append(gotPaths, blob.Path)
		if want := "body of " + blob.Path + "\n"; string(blob.Raw) != want {
			t.Errorf("%s = %q, want %q", blob.Path, blob.Raw, want)
		}
	}
	if !reflect.DeepEqual(gotPaths, wantPaths) {
		t.Fatalf("paths = %v, want sorted %v", gotPaths, wantPaths)
	}
	if got := spawns.Load(); got != 2 {
		t.Fatalf("git spawns for %d selected files = %d, want 2 (ls-tree + one cat-file --batch)", len(wantPaths), got)
	}
}

// Nothing selected means no batch process: the reader starts on its first read.
func TestVisitTreeBlobsSelectingNothingSpawnsOnlyTheListing(t *testing.T) {
	t.Parallel()
	repo, head := treeBlobsRepo(t, map[string]string{"space.yaml": "space: loop\n"})
	ctx, spawns := withContractGitSpawnCounter(t.Context())
	blobs, err := collectTreeBlobs(ctx, repo, head, isYAMLEvent, 1024)
	if err != nil || len(blobs) != 0 {
		t.Fatalf("VisitTreeBlobs = %d blobs, %v; want none", len(blobs), err)
	}
	if got := spawns.Load(); got != 1 {
		t.Fatalf("spawns = %d, want 1 (the listing only)", got)
	}
}

// A blob over the bound is refused by name, never returned truncated, and a
// blob under it still reads.
func TestVisitTreeBlobsRefusesAnOversizeBlob(t *testing.T) {
	t.Parallel()
	repo, head := treeBlobsRepo(t, map[string]string{
		"axon/events/2026/small.yaml": "ok\n",
		"axon/events/2026/zbig.yaml":  strings.Repeat("0123456789", 100),
	})
	_, err := collectTreeBlobs(t.Context(), repo, head, isYAMLEvent, 100)
	if !errors.Is(err, ErrContractBoundedResult) || !strings.Contains(err.Error(), "axon/events/2026/zbig.yaml") {
		t.Fatalf("oversize blob: err = %v, want ErrContractBoundedResult naming axon/events/2026/zbig.yaml", err)
	}
}

// A selected path that is a symlink or a submodule is an error that names it. A
// path the selector refuses is never looked at, whatever it is.
func TestVisitTreeBlobsRefusesANonRegularEntryNamingItsPath(t *testing.T) {
	t.Parallel()

	symlink := func(t *testing.T, repo string) {
		if err := os.Symlink("../../../space.yaml", filepath.Join(repo, "axon", "events", "2026", "LINK.yaml")); err != nil {
			t.Fatal(err)
		}
		contractTestGit(t, repo, "add", ".")
	}
	submodule := func(t *testing.T, repo string) {
		oid := strings.TrimSpace(contractTestGitOutput(t, repo, "rev-parse", "HEAD"))
		contractTestGit(t, repo, "update-index", "--add", "--cacheinfo", "160000,"+oid+",axon/events/2026/LINK.yaml")
	}
	for _, tc := range []struct {
		name     string
		plant    func(t *testing.T, repo string)
		selected func(string) bool
		wantErr  bool
	}{
		{"symlink under an event path", symlink, isYAMLEvent, true},
		{"submodule under an event path", submodule, isYAMLEvent, true},
		{"symlink the selector excludes", symlink, func(p string) bool { return isYAMLEvent(p) && !strings.HasSuffix(p, "LINK.yaml") }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo, _ := treeBlobsRepo(t, map[string]string{
				"space.yaml":                  "space: loop\n",
				"axon/events/2026/E01.yaml":   "one\n",
				"axon/events/2026/ZZZ01.yaml": "two\n",
			})
			tc.plant(t, repo)
			contractTestGit(t, repo, "commit", "-q", "-m", "plant")
			head := strings.TrimSpace(contractTestGitOutput(t, repo, "rev-parse", "HEAD"))

			blobs, err := collectTreeBlobs(t.Context(), repo, head, tc.selected, 1024)
			if !tc.wantErr {
				if err != nil || len(blobs) != 2 {
					t.Fatalf("VisitTreeBlobs = %d blobs, %v; want the 2 regular events", len(blobs), err)
				}
				return
			}
			if !errors.Is(err, ErrContractUnsafeEntry) || !strings.Contains(err.Error(), "axon/events/2026/LINK.yaml") {
				t.Fatalf("err = %v, want ErrContractUnsafeEntry naming axon/events/2026/LINK.yaml", err)
			}
			if blobs != nil {
				t.Fatalf("a refused read returned %d blobs, want none", len(blobs))
			}
		})
	}
}

// An argument that git would read as an option is refused before git runs.
func TestVisitTreeBlobsRefusesAnInvalidCommitReference(t *testing.T) {
	t.Parallel()
	repo, _ := treeBlobsRepo(t, map[string]string{"space.yaml": "space: loop\n"})
	for _, commit := range []string{"", "--output=/tmp/x", "abc\ndef", "abc\rdef", "abc\x00def"} {
		ctx, spawns := withContractGitSpawnCounter(t.Context())
		_, err := collectTreeBlobs(ctx, repo, commit, isYAMLEvent, 1024)
		if !errors.Is(err, ErrContractObjectUnavailable) || !strings.Contains(err.Error(), "invalid commit reference") {
			t.Errorf("commit %q: err = %v, want ErrContractObjectUnavailable \"invalid commit reference\"", commit, err)
		}
		// git would refuse most of these itself; the guard is that it is never asked.
		if got := spawns.Load(); got != 0 {
			t.Errorf("commit %q: %d git spawns, want 0", commit, got)
		}
	}
}

// A history longer than one pipelining window (contractBatchWindow requests in
// flight) is read in order, byte for byte, still for two processes. 150 blobs
// cross two window boundaries; each body names its own path, so a reply matched
// to the wrong request cannot pass.
func TestVisitTreeBlobsAcrossWindowBoundariesKeepsEveryReplyWithItsRequest(t *testing.T) {
	t.Parallel()
	const count = 150
	files := map[string]string{}
	var wantPaths []string
	for i := 0; i < count; i++ {
		rel := fmt.Sprintf("axon/events/2026/E%03d.yaml", i)
		files[rel] = strings.Repeat("body of "+rel+"\n", 1+i%7)
		wantPaths = append(wantPaths, rel)
	}
	repo, head := treeBlobsRepo(t, files)

	ctx, spawns := withContractGitSpawnCounter(t.Context())
	blobs, err := collectTreeBlobs(ctx, repo, head, isYAMLEvent, 4096)
	if err != nil {
		t.Fatalf("VisitTreeBlobs: %v", err)
	}
	if len(blobs) != count {
		t.Fatalf("read %d blobs, want %d", len(blobs), count)
	}
	for i, blob := range blobs {
		if blob.Path != wantPaths[i] || string(blob.Raw) != files[wantPaths[i]] {
			t.Fatalf("blob %d = %s %q, want %s %q", i, blob.Path, blob.Raw, wantPaths[i], files[wantPaths[i]])
		}
	}
	if got := spawns.Load(); got != 2 {
		t.Fatalf("spawns for %d blobs = %d, want 2", count, got)
	}
}

// A refusal in the middle of a window ends the call with that entry's own error,
// and the reader is still usable afterwards: replies to requests already written
// are never left in the pipe for the next read to mistake for its own.
func TestReadBlobsMidWindowRefusalNamesTheEntryAndLeavesTheReaderUsable(t *testing.T) {
	t.Parallel()
	files := map[string]string{}
	for i := 0; i < 70; i++ {
		files[fmt.Sprintf("axon/events/2026/E%03d.yaml", i)] = fmt.Sprintf("small %d\n", i)
	}
	const big = "axon/events/2026/E040.yaml"
	files[big] = strings.Repeat("x", 600)
	repo, head := treeBlobsRepo(t, files)

	ctx, spawns := withContractGitSpawnCounter(t.Context())
	entries, err := contractGitListTree(ctx, repo, head, true)
	if err != nil {
		t.Fatal(err)
	}
	reader := newContractGitBatchReader(ctx, repo)
	defer func() {
		if err := reader.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()

	_, err = reader.readBlobs(ctx, entries, 256)
	if !errors.Is(err, ErrContractBoundedResult) || !strings.Contains(err.Error(), big) {
		t.Fatalf("readBlobs error = %v, want ErrContractBoundedResult naming %s", err, big)
	}
	for _, entry := range entries {
		if entry.Path == big {
			continue
		}
		raw, err := reader.readBlob(ctx, entry, 256)
		if err != nil || string(raw) != files[entry.Path] {
			t.Fatalf("after the refusal %s = %q, %v; want %q", entry.Path, raw, err, files[entry.Path])
		}
	}
	// ls-tree, the batch that was stopped at the refusal, and its replacement.
	if got := spawns.Load(); got != 3 {
		t.Fatalf("spawns = %d, want 3", got)
	}
}

// A refusal after the first batches does not take those batches with it: they
// were already visited and dropped, which is what bounds memory by the batch
// and not by the history. A read that held every blob before visiting any
// would have visited none. The visit ran for exactly the whole batches before
// the batch holding the refused path, and the refusal is that path's own.
func TestVisitTreeBlobsVisitsEachBatchBeforeReadingTheNext(t *testing.T) {
	t.Parallel()
	const count = 150
	refusedAt := 3*treeBlobsBatch + 4 // inside the fourth batch
	files := map[string]string{}
	var refused string
	for i := 0; i < count; i++ {
		rel := fmt.Sprintf("axon/events/2026/E%03d.yaml", i)
		files[rel] = "small\n"
		if i == refusedAt {
			files[rel] = strings.Repeat("x", 600)
			refused = rel
		}
	}
	repo, head := treeBlobsRepo(t, files)

	visited := 0
	err := VisitTreeBlobs(t.Context(), repo, head, isYAMLEvent, 256, func(TreeBlob) error {
		visited++
		return nil
	})
	if !errors.Is(err, ErrContractBoundedResult) || !strings.Contains(err.Error(), refused) {
		t.Fatalf("err = %v, want ErrContractBoundedResult naming %s", err, refused)
	}
	if want := 3 * treeBlobsBatch; visited != want {
		t.Fatalf("visited %d blobs before the refusal, want %d (the three whole batches before the refused one)", visited, want)
	}
}

// The visitor's own error ends the walk as itself, and nothing after the blob
// that returned it is visited.
func TestVisitTreeBlobsStopsAtTheVisitorsErrorAndReturnsIt(t *testing.T) {
	t.Parallel()
	files := map[string]string{}
	for i := 0; i < 100; i++ {
		files[fmt.Sprintf("axon/events/2026/E%03d.yaml", i)] = "small\n"
	}
	repo, head := treeBlobsRepo(t, files)

	sentinel := errors.New("visitor refused")
	var visited []string
	err := VisitTreeBlobs(t.Context(), repo, head, isYAMLEvent, 256, func(blob TreeBlob) error {
		visited = append(visited, blob.Path)
		if len(visited) == 40 {
			return sentinel
		}
		return nil
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want the visitor's own error", err)
	}
	if len(visited) != 40 {
		t.Fatalf("visited %d blobs, want 40: nothing after the failing blob may be visited", len(visited))
	}
}
