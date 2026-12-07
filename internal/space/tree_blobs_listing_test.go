package space

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ydnikolaev/a2ahub/testkit/gitfixture"
)

// largeTreeRepo commits a tree of count event documents, all the same blob,
// written through one `update-index --index-info` rather than count processes.
// It returns the repository and the commit.
func largeTreeRepo(t *testing.T, count int) (repo, head string) {
	t.Helper()
	repo = newContractHistoryRepo(t)
	body := filepath.Join(repo, "body.txt")
	if err := os.WriteFile(body, []byte("one shared event body\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	oid := strings.TrimSpace(contractTestGitOutput(t, repo, "hash-object", "-w", "body.txt"))

	var index strings.Builder
	for i := 0; i < count; i++ {
		fmt.Fprintf(&index, "100644 %s\t%s\n", oid, fmt.Sprintf("axon/events/2026/E%06d.yaml", i))
	}
	cmd := exec.Command("git", gitfixture.Args("update-index", "--add", "--index-info")...)
	cmd.Dir = repo
	cmd.Stdin = strings.NewReader(index.String())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("git update-index --index-info: %v\n%s", err, stderr.String())
	}
	contractTestGit(t, repo, "commit", "-q", "-m", "large tree")
	return repo, strings.TrimSpace(contractTestGitOutput(t, repo, "rev-parse", "HEAD"))
}

// The whole-tree listing carries each entry's mode, type and object id, ~83
// bytes for a path this short, so a tree of 15,000 files lists at ~1.25 MiB:
// over the 1 MiB ceiling the bounded subtree listings keep. The tree read has
// its own ceiling and must read it. Under the 1 MiB cap this failed every land
// with ErrContractObjectUnavailable at ~12,000 entries.
func TestVisitTreeBlobsReadsATreeWhoseListingExceedsOneMiB(t *testing.T) {
	t.Parallel()
	const count = 15000
	repo, head := largeTreeRepo(t, count)

	// The fixture really is over the cap the other callers keep.
	listing, err := contractGitBytes(t.Context(), repo, 64<<20, "ls-tree", "-z", "-r", "--full-tree", head)
	if err != nil {
		t.Fatal(err)
	}
	if len(listing) <= maxContractGitListingBytes {
		t.Fatalf("fixture listing is %d bytes, want over %d: it no longer exercises the cap", len(listing), maxContractGitListingBytes)
	}

	visited := 0
	err = VisitTreeBlobs(t.Context(), repo, head, isYAMLEvent, 1024, func(blob TreeBlob) error {
		if string(blob.Raw) != "one shared event body\n" {
			t.Fatalf("%s = %q", blob.Path, blob.Raw)
		}
		visited++
		return nil
	})
	if err != nil {
		t.Fatalf("VisitTreeBlobs over a %d-byte listing: %v", len(listing), err)
	}
	if visited != count {
		t.Fatalf("visited %d blobs, want %d", visited, count)
	}
}
