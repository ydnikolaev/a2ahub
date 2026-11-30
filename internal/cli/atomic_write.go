package cli

import (
	"fmt"
	"os"
	"path/filepath"
)

// atomicWriteFile replaces path with data in one step: the bytes go to a temp
// file in the same directory (so the rename stays on one filesystem), are
// synced, and only then renamed over path. A reader — or a process killed
// mid-write — sees the old file or the new one, never a truncated config. A
// leftover temp file is removed on every failure.
//
// It has os.WriteFile's signature so it drops into the injectable write seams.
// The file keeps the mode of the file it replaces; perm applies only when path
// does not exist yet.
func atomicWriteFile(path string, data []byte, perm os.FileMode) (err error) {
	if info, statErr := os.Stat(path); statErr == nil {
		perm = info.Mode().Perm()
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file for %s: %w", path, err)
	}
	tmpPath := tmp.Name()
	defer func() {
		if err != nil {
			_ = os.Remove(tmpPath) // reason: best-effort cleanup of our own temp file on a failed write; the original error is the one reported
		}
	}()
	if err = tmp.Chmod(perm); err != nil {
		_ = tmp.Close() // reason: the chmod error is the one reported
		return fmt.Errorf("chmod temp file for %s: %w", path, err)
	}
	if _, err = tmp.Write(data); err != nil {
		_ = tmp.Close() // reason: the write error is the one reported
		return fmt.Errorf("write temp file for %s: %w", path, err)
	}
	if err = tmp.Sync(); err != nil {
		_ = tmp.Close() // reason: the sync error is the one reported
		return fmt.Errorf("sync temp file for %s: %w", path, err)
	}
	if err = tmp.Close(); err != nil {
		return fmt.Errorf("close temp file for %s: %w", path, err)
	}
	if err = os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("replace %s: %w", path, err)
	}
	return nil
}
