package cli

import (
	"os"
	"path/filepath"
	"testing"
)

// TestAtomicWriteFileReplacesInPlaceAndLeavesNoTemp: the target ends with the new
// bytes and its own mode, and no temp file is left in its directory — on a
// replace, a create, and a failure.
func TestAtomicWriteFileReplacesInPlaceAndLeavesNoTemp(t *testing.T) {
	t.Parallel()

	t.Run("replace keeps the existing mode", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		path := filepath.Join(dir, "config.yaml")
		if err := os.WriteFile(path, []byte("old: 1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := atomicWriteFile(path, []byte("new: 2\n"), 0o644); err != nil {
			t.Fatalf("atomicWriteFile: %v", err)
		}
		got, err := os.ReadFile(path)
		if err != nil || string(got) != "new: 2\n" {
			t.Fatalf("content = %q, %v; want the new bytes", got, err)
		}
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("mode = %v, %v; want the replaced file's 0600", info.Mode().Perm(), err)
		}
		assertOnlyFile(t, dir, "config.yaml")
	})

	t.Run("the old bytes are never rewritten in place", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		path := filepath.Join(dir, "config.yaml")
		alias := filepath.Join(dir, "alias.yaml")
		if err := os.WriteFile(path, []byte("old: 1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		// A second name for the same inode: a write that truncates and refills the
		// file changes what this name reads too; a rename-replace does not.
		if err := os.Link(path, alias); err != nil {
			t.Fatalf("hard link: %v", err)
		}
		if err := atomicWriteFile(path, []byte("new: 2\n"), 0o644); err != nil {
			t.Fatalf("atomicWriteFile: %v", err)
		}
		if got, err := os.ReadFile(alias); err != nil || string(got) != "old: 1\n" {
			t.Fatalf("the old inode was rewritten in place: %q, %v", got, err)
		}
	})

	t.Run("create uses the requested mode", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		path := filepath.Join(dir, "config.yaml")
		if err := atomicWriteFile(path, []byte("a: 1\n"), 0o644); err != nil {
			t.Fatalf("atomicWriteFile: %v", err)
		}
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0o644 {
			t.Fatalf("mode = %v, %v; want 0644", info.Mode().Perm(), err)
		}
		assertOnlyFile(t, dir, "config.yaml")
	})

	t.Run("a failed rename removes the temp and keeps the target", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		path := filepath.Join(dir, "config.yaml")
		// A directory at the target makes the final rename fail after the temp
		// file has been written.
		if err := os.MkdirAll(filepath.Join(path, "keep"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := atomicWriteFile(path, []byte("x"), 0o644); err == nil {
			t.Fatal("writing over a directory succeeded")
		}
		assertOnlyFile(t, dir, "config.yaml")
	})
}

func assertOnlyFile(t *testing.T, dir, want string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != want {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("directory holds %v, want only %s (a temp file was left behind)", names, want)
	}
}
