package contractwiring

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/contract"
)

// TestFreezePublicationCandidateFreezesAContractUnderAnOwnedPreviousID: after
// `a2a space rename-system beta gamma`, gamma freezes XC-beta-feed from the
// beta/provides/feed tree its earlier versions live in. The id's system is the
// section; the writer stays gamma. An id under a system gamma does not own is
// refused, and so is the same id when no previous ids are supplied.
func TestFreezePublicationCandidateFreezesAContractUnderAnOwnedPreviousID(t *testing.T) {
	t.Parallel()

	mirrorDir := t.TempDir()
	dir := filepath.Join(mirrorDir, "beta", "provides", "feed")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "contract.md"), []byte("descriptor\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	runFixtureGit(t, mirrorDir, "init", "-q")
	runFixtureGit(t, mirrorDir, "add", "-A")
	runFixtureGit(t, mirrorDir, "commit", "-q", "-m", "seed candidate")

	reader, source, err := FreezePublicationCandidate(context.Background(), "gamma", []string{"beta"}, "", mirrorDir, "XC-beta-feed", "")
	if err != nil {
		t.Fatalf("FreezePublicationCandidate under an owned previous id: %v", err)
	}
	if source.Kind != contract.CandidateSourceMirror || source.Fingerprint == "" {
		t.Fatalf("source = %+v, want a non-empty mirror-sourced fingerprint", source)
	}
	snapshot, err := reader.ReadContractPublicationCandidate(context.Background())
	if err != nil {
		t.Fatalf("ReadContractPublicationCandidate: %v", err)
	}
	if len(snapshot.Files) != 1 || snapshot.Files[0].Path != "contract.md" {
		t.Fatalf("snapshot files = %+v, want exactly contract.md from beta/provides/feed", snapshot.Files)
	}

	for name, owned := range map[string][]string{"no previous ids": nil, "another system's id": {"delta"}} {
		_, _, err := FreezePublicationCandidate(context.Background(), "gamma", owned, "", mirrorDir, "XC-beta-feed", "")
		if err == nil || !strings.Contains(err.Error(), "is not owned by gamma") {
			t.Fatalf("%s: err = %v, want `is not owned by gamma`", name, err)
		}
	}
}
