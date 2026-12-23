// size: small
package surface

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

const testPage = "---\nname: a2ahub\ndescription: test\n---\n\n# a2ahub\n"

// testFiles is an embedded skill of two pages.
func testFiles(ref string) fstest.MapFS {
	return fstest.MapFS{
		"a2ahub/SKILL.md":            {Data: []byte(testPage)},
		"a2ahub/reference/errors.md": {Data: []byte(ref)},
	}
}

func testTree(t *testing.T, version string) Tree {
	t.Helper()
	tree, err := LoadTree(testFiles("errors\n"), version)
	if err != nil {
		t.Fatalf("LoadTree: %v", err)
	}
	return tree
}

func put(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func link(t *testing.T, dest, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dest, path); err != nil {
		t.Fatal(err)
	}
}

func text(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// snapshot is every path under dir with what it holds, so two calls compare a
// whole folder at once.
func snapshot(t *testing.T, dir string) string {
	t.Helper()
	var out strings.Builder
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		out.WriteString(strings.TrimPrefix(p, dir) + " " + d.Type().String())
		switch {
		case d.Type()&os.ModeSymlink != 0:
			dest, err := os.Readlink(p)
			if err != nil {
				return err
			}
			out.WriteString(" -> " + dest)
		case !d.IsDir():
			out.WriteString(" " + text(t, p))
		}
		out.WriteString("\n")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestLoadTreeStampsTheVersion(t *testing.T) {
	t.Parallel()
	old, now := testTree(t, "1.0.0"), testTree(t, "1.0.1")
	want := "---\nname: a2ahub\ndescription: test\nmetadata:\n  version: \"1.0.0\"\n---\n\n# a2ahub\n"
	if got := string(old.files[entryFile]); got != want {
		t.Errorf("SKILL.md = %q, want %q", got, want)
	}
	if old.digest == now.digest {
		t.Error("two versions share a digest, so a refresh would keep the old version's stamp")
	}
	// Doctor and earlier binaries read the marker and the version out of this text.
	head := "<!-- a2ahub-skill-install -->\n# a2ahub skill — installed artifact\n\n" +
		"Written by `a2a skill install` / `a2a init` (a2a 1.0.0).\n"
	if got := string(old.provenance()); !strings.HasPrefix(got, head) {
		t.Errorf("PROVENANCE.md starts with %.150q, want %q", got, head)
	}
	if got := digestOf(string(old.provenance())); got != old.digest {
		t.Errorf("the digest line reads back as %q, want %q", got, old.digest)
	}
	_, err := LoadTree(fstest.MapFS{"a2ahub/SKILL.md": {Data: []byte("# no front matter\n")}}, "1.0.0")
	if !errors.Is(err, ErrNoFrontMatter) {
		t.Errorf("a page with no front matter: err = %v, want ErrNoFrontMatter", err)
	}
}

func TestInstallAndCompare(t *testing.T) {
	t.Parallel()
	root, tree := t.TempDir(), testTree(t, "1.0.0")
	copyDir := filepath.Join(root, "docs", "a2a")
	put(t, filepath.Join(copyDir, "notes.md"), "mine\n")

	if _, err := Install(root, "docs/a2a", tree, false); !errors.Is(err, ErrForeignTarget) {
		t.Fatalf("a folder with someone's file: err = %v, want ErrForeignTarget", err)
	}
	if got := text(t, filepath.Join(copyDir, "notes.md")); got != "mine\n" {
		t.Fatalf("the refused install changed the file to %q", got)
	}
	if n, err := Install(root, "docs/a2a", tree, true); err != nil || n != 2 {
		t.Fatalf("Install with force = %d, %v, want 2 files", n, err)
	}
	if diff, err := Compare(root, "docs/a2a", tree); err != nil || diff.Count() != 0 || diff.Total != 2 {
		t.Fatalf("a fresh install compares as %+v, %v", diff, err)
	}

	put(t, filepath.Join(copyDir, entryFile), "edited\n")
	put(t, filepath.Join(copyDir, "reference", provenanceFile), "deeper\n")
	if err := os.Remove(filepath.Join(copyDir, "reference", "errors.md")); err != nil {
		t.Fatal(err)
	}
	diff, err := Compare(root, "docs/a2a", tree)
	if err != nil || strings.Join(diff.Modified, " ") != entryFile ||
		strings.Join(diff.Missing, " ") != "reference/errors.md" ||
		strings.Join(diff.Unexpected, " ") != "reference/PROVENANCE.md" {
		t.Fatalf("Compare = %+v, %v", diff, err)
	}
	if _, err := Install(root, "docs/a2a", tree, false); err != nil {
		t.Fatalf("a refresh of our own copy: %v", err)
	}
	if diff, err := Compare(root, "docs/a2a", tree); err != nil || diff.Count() != 0 {
		t.Fatalf("a refreshed copy compares as %+v, %v", diff, err)
	}
}

// A2AHUB-047: a folder that leads out of the repository is never written.
func TestInstallAndLinkStayInTheRepository(t *testing.T) {
	t.Parallel()
	world, tree := t.TempDir(), testTree(t, "1.0.0")
	root, outside := filepath.Join(world, "repo"), filepath.Join(world, "outside")
	put(t, filepath.Join(outside, "keep.md"), "keep\n")
	before := snapshot(t, outside)
	link(t, outside, filepath.Join(root, ".a2ahub"))
	link(t, outside, filepath.Join(root, ".claude", "skills"))

	if _, err := Install(root, OldCopyDir, tree, true); err == nil {
		t.Error("Install followed a link out of the repository")
	}
	claude, _ := ByID("claude")
	if _, err := Link(root, claude, "docs/a2a", true); err == nil {
		t.Error("Link followed a link out of the repository")
	}
	if after := snapshot(t, outside); after != before {
		t.Errorf("the folder outside changed:\n%s\nwant\n%s", after, before)
	}
}
