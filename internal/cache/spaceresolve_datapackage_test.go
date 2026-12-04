package cache

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/space"
)

const testPackageID = "DP-axon-20261204-ab12"

// seedPackage creates "<section>/data/<id>/manifest.json" under root — the
// shape a delivered package has in a mirror.
func seedPackage(t *testing.T, root, section, id string) {
	t.Helper()
	dir := filepath.Join(root, section, "data", id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestResolveDataPackageSpace(t *testing.T) {
	t.Parallel()

	refs := []space.Ref{{ID: "alpha"}, {ID: "bravo"}, {ID: "charlie"}}
	rig := func(t *testing.T) (map[string]string, func(space.Ref) string) {
		t.Helper()
		byID := map[string]string{}
		for _, ref := range refs {
			byID[ref.ID] = t.TempDir()
		}
		return byID, mirrorDirByID(byID)
	}

	t.Run("exactly one holder is the answer, wherever it sits in the list", func(t *testing.T) {
		t.Parallel()
		byID, mirrorDir := rig(t)
		seedPackage(t, byID["bravo"], "axon", testPackageID)
		ref, err := ResolveDataPackageSpace(refs, mirrorDir, testPackageID)
		if err != nil {
			t.Fatalf("ResolveDataPackageSpace: %v", err)
		}
		if ref.ID != "bravo" {
			t.Fatalf("resolved %q, want bravo", ref.ID)
		}
	})

	t.Run("a consumer's section holds the package's space as well", func(t *testing.T) {
		t.Parallel()
		byID, mirrorDir := rig(t)
		seedPackage(t, byID["charlie"], "beta", testPackageID)
		ref, err := ResolveDataPackageSpace(refs, mirrorDir, testPackageID)
		if err != nil || ref.ID != "charlie" {
			t.Fatalf("ResolveDataPackageSpace = %q, %v; want charlie", ref.ID, err)
		}
	})

	t.Run("two holders are ambiguous, naming both", func(t *testing.T) {
		t.Parallel()
		byID, mirrorDir := rig(t)
		seedPackage(t, byID["alpha"], "axon", testPackageID)
		seedPackage(t, byID["charlie"], "axon", testPackageID)
		_, err := ResolveDataPackageSpace(refs, mirrorDir, testPackageID)
		var ambiguous *DataPackageAmbiguousError
		if !errors.As(err, &ambiguous) {
			t.Fatalf("err = %v, want *DataPackageAmbiguousError", err)
		}
		if got := strings.Join(ambiguous.Holders, ","); got != "alpha,charlie" {
			t.Fatalf("holders = %q, want alpha,charlie", got)
		}
		var missing *ArtifactSpaceNotFoundError
		if errors.As(err, &missing) {
			t.Fatalf("an ambiguous package must not read as a miss: a fetch cannot cure it")
		}
	})

	t.Run("no holder is the REF-025 miss naming every space walked", func(t *testing.T) {
		t.Parallel()
		_, mirrorDir := rig(t)
		_, err := ResolveDataPackageSpace(refs, mirrorDir, testPackageID)
		var missing *ArtifactSpaceNotFoundError
		if !errors.As(err, &missing) {
			t.Fatalf("err = %v, want *ArtifactSpaceNotFoundError", err)
		}
		if got := strings.Join(missing.Searched, ","); got != "alpha,bravo,charlie" {
			t.Fatalf("searched = %q, want alpha,bravo,charlie", got)
		}
	})

	t.Run("a mirror that was never cloned holds nothing and is not an error", func(t *testing.T) {
		t.Parallel()
		byID, _ := rig(t)
		byID["alpha"] = filepath.Join(byID["alpha"], "never-cloned")
		seedPackage(t, byID["bravo"], "axon", testPackageID)
		ref, err := ResolveDataPackageSpace(refs, mirrorDirByID(byID), testPackageID)
		if err != nil || ref.ID != "bravo" {
			t.Fatalf("ResolveDataPackageSpace = %q, %v; want bravo", ref.ID, err)
		}
	})

	t.Run("a package under .git or a stray file named data is not a holder", func(t *testing.T) {
		t.Parallel()
		byID, mirrorDir := rig(t)
		seedPackage(t, byID["alpha"], ".git", testPackageID)
		if err := os.MkdirAll(filepath.Join(byID["bravo"], "axon"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(byID["bravo"], "axon", "data"), []byte("not a dir\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		seedPackage(t, byID["charlie"], "axon", testPackageID)
		ref, err := ResolveDataPackageSpace(refs, mirrorDir, testPackageID)
		if err != nil || ref.ID != "charlie" {
			t.Fatalf("ResolveDataPackageSpace = %q, %v; want charlie", ref.ID, err)
		}
	})

	t.Run("a mirror that cannot be read is an error, not a clean negative", func(t *testing.T) {
		t.Parallel()
		byID, _ := rig(t)
		notADir := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(notADir, []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		byID["alpha"] = notADir
		seedPackage(t, byID["bravo"], "axon", testPackageID)
		_, err := ResolveDataPackageSpace(refs, mirrorDirByID(byID), testPackageID)
		if err == nil || !strings.Contains(err.Error(), `cannot judge space "alpha"`) {
			t.Fatalf("err = %v, want a refusal naming space alpha", err)
		}
	})

	t.Run("an id that is not a data package is refused, never joined into a path", func(t *testing.T) {
		t.Parallel()
		_, mirrorDir := rig(t)
		for _, id := range []string{"XQ-axon-20261204-ab12", "../etc", "DP-../x", ""} {
			if _, err := ResolveDataPackageSpace(refs, mirrorDir, id); err == nil || !strings.Contains(err.Error(), "not a data package id") {
				t.Fatalf("ResolveDataPackageSpace(%q) err = %v, want a not-a-data-package refusal", id, err)
			}
		}
	})
}
