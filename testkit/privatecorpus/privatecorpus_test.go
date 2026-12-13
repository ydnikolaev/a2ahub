package privatecorpus

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ydnikolaev/a2ahub/testkit/gitfixture"
)

// sparseRoot is the one git work tree TestExistsOrSparseSkipped reads, built
// once by TestMain (#build-once): present.md on disk, skipped.md tracked with
// the skip-worktree bit and off disk, renamed.md tracked and off disk without
// the bit. sparseErr names why it is empty when the build failed.
var sparseRoot, sparseErr string

func TestMain(m *testing.M) {
	os.Exit(runWithSparseFixture(m))
}

// runWithSparseFixture builds sparseRoot, runs the package's tests, and
// removes it. A failed build leaves sparseRoot empty, so the one test that
// reads it fails naming sparseErr instead of the whole package dying here.
func runWithSparseFixture(m *testing.M) int {
	gitfixture.HardenEnv()
	dir, err := os.MkdirTemp("", "privatecorpus-sparse-")
	if err != nil {
		sparseErr = err.Error()
		return m.Run()
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if err := buildSparseFixture(dir); err != nil {
		sparseErr = err.Error()
	} else {
		sparseRoot = dir
	}
	return m.Run()
}

func buildSparseFixture(root string) error {
	for _, rel := range []string{"present.md", "skipped.md", "renamed.md"} {
		if err := os.WriteFile(filepath.Join(root, rel), []byte("x\n"), 0o644); err != nil {
			return fmt.Errorf("seed %s: %w", rel, err)
		}
	}
	for _, args := range [][]string{
		{"init", "-q"},
		{"add", "present.md", "skipped.md", "renamed.md"},
		{"update-index", "--skip-worktree", "--", "skipped.md"},
	} {
		cmd := exec.Command("git", gitfixture.Args(append([]string{"-C", root}, args...)...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("git %v: %w\n%s", args, err, out)
		}
	}
	for _, rel := range []string{"skipped.md", "renamed.md"} {
		if err := os.Remove(filepath.Join(root, rel)); err != nil {
			return fmt.Errorf("take %s off disk: %w", rel, err)
		}
	}
	return nil
}

// TestSkipWithoutPrivateCorpusSkipsWhenAbsent is the public-checkout arm:
// the exact path passed does not exist, so the test must skip, announcing
// the path it looked for.
func TestSkipWithoutPrivateCorpusSkipsWhenAbsent(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "docs")

	var sub *testing.T
	reachedAfter := false
	t.Run("subject", func(st *testing.T) {
		sub = st
		SkipWithoutPrivateCorpus(st, missing)
		reachedAfter = true
	})

	if !sub.Skipped() {
		t.Fatalf("SkipWithoutPrivateCorpus did not skip for an absent path %s", missing)
	}
	if reachedAfter {
		t.Fatalf("code after SkipWithoutPrivateCorpus ran — Skip should have stopped the goroutine")
	}
}

// TestSkipMessageNamesThePath: the skip message is the only thing an
// operator sees in a CI log; it must name the exact path, not a generic
// "corpus missing". skipMessage is the pure formatter SkipWithoutPrivateCorpus
// calls, tested directly rather than by scraping *testing.T's own log.
func TestSkipMessageNamesThePath(t *testing.T) {
	got := skipMessage("docs/features/some-spec.md")
	if !strings.Contains(got, "docs/features/some-spec.md") {
		t.Fatalf("skipMessage(...) = %q, does not name the absent path", got)
	}
	if !strings.Contains(got, "public checkout") {
		t.Fatalf("skipMessage(...) = %q, does not say WHY (public checkout)", got)
	}
}

// TestSkipWithoutPrivateCorpusDoesNotSkipWhenPresent is the private-tree
// arm: the exact path passed exists, so the test must NOT skip and must run
// to completion. This is the half that keeps the helper from becoming a way
// for a test to vanish where it is supposed to run.
func TestSkipWithoutPrivateCorpusDoesNotSkipWhenPresent(t *testing.T) {
	dir := t.TempDir()
	present := filepath.Join(dir, "docs")
	if err := os.Mkdir(present, 0o755); err != nil {
		t.Fatalf("seed fixture: %v", err)
	}

	var sub *testing.T
	reachedAfter := false
	t.Run("subject", func(st *testing.T) {
		sub = st
		SkipWithoutPrivateCorpus(st, present)
		reachedAfter = true
	})

	if sub.Skipped() {
		t.Fatalf("SkipWithoutPrivateCorpus skipped for a PRESENT path %s — a present root must never be treated as the public-checkout case", present)
	}
	if !reachedAfter {
		t.Fatalf("code after SkipWithoutPrivateCorpus did not run for a present path — the test would vanish instead of judging the corpus")
	}
}

// TestSkipWithoutPrivateCorpusOnlyExaminesTheGivenPath is the asymmetry
// documented on SkipWithoutPrivateCorpus and the property the epic flags as
// the likeliest thing to get wrong, stated as what it actually is: this
// function's verdict depends ONLY on os.Stat(path) for the exact path
// passed — it never walks beneath it, so a caller that passes a PRESENT
// parent directory gets "do not skip" regardless of what is or is not
// inside that directory. A present parent with a missing LEAF file is
// therefore never this function's call to make; the leaf read is the
// caller's own subsequent code (os.ReadFile, in every real call site) and
// fails through Go's normal error path, which the "does not skip when
// present" case above already proves this function does not intercept.
// internal/html and internal/localserver's TestImportBoundaryMatchesADR001
// exercise the full chain (root present, leaf missing -> t.Fatalf, not
// t.Skip) against the real corpus; reproducing a *testing.T failure cleanly
// inside this package's own suite would need subprocess self-exec
// machinery this repo does not otherwise use for a property already
// covered by construction.
func TestSkipWithoutPrivateCorpusOnlyExaminesTheGivenPath(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "docs")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatalf("seed fixture: %v", err)
	}
	// A file beneath root that SkipWithoutPrivateCorpus is never told about.
	// If this function walked the directory, an empty one would look
	// suspicious; it must still not skip, because it only ever looks at the
	// exact path argument.
	if empty, err := os.ReadDir(root); err != nil || len(empty) != 0 {
		t.Fatalf("fixture setup: root is not an empty directory: %v %v", empty, err)
	}

	var sub *testing.T
	t.Run("subject", func(st *testing.T) {
		sub = st
		SkipWithoutPrivateCorpus(st, root)
	})

	if sub.Skipped() {
		t.Fatalf("SkipWithoutPrivateCorpus skipped for a present-but-empty directory — it must judge only os.Stat(path), never the directory's contents")
	}
}

// TestExistsOrSparseSkipped proves the three states a tracked path can be in
// and the one that is not tracked: on disk, skip-worktree and off disk (the
// devkit lane tree), off disk WITHOUT the bit (a rename git never saw), and
// not in the index at all. Only the second is new: the bit is the exemption,
// never the absence.
func TestExistsOrSparseSkipped(t *testing.T) {
	root := sparseRoot
	if root == "" {
		t.Fatalf("the sparse fixture was not built: %s", sparseErr)
	}

	if err := ExistsOrSparseSkipped(root, "present.md"); err != nil {
		t.Errorf("a file on disk was refused: %v", err)
	}
	if err := ExistsOrSparseSkipped(root, "skipped.md"); err != nil {
		t.Errorf("a tracked skip-worktree path with no file was refused: %v", err)
	}
	if err := ExistsOrSparseSkipped(root, "renamed.md"); !os.IsNotExist(err) {
		t.Errorf("a tracked path absent WITHOUT the skip-worktree bit must still be missing, got %v", err)
	}
	if err := ExistsOrSparseSkipped(root, "never-tracked.md"); !os.IsNotExist(err) {
		t.Errorf("an untracked absent path must be missing, got %v", err)
	}
}
