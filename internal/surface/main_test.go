// size: small
package surface

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// testRoot is the one temporary folder of this package's tests
// (standards/testing-go.md#worlds). TestMain makes it and removes it.
var testRoot string

func TestMain(m *testing.M) {
	os.Exit(runInTestRoot(m))
}

func runInTestRoot(m *testing.M) int {
	dir, err := os.MkdirTemp("", "a2a-surface-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "make the test root:", err)
		return 1
	}
	defer func() { _ = os.RemoveAll(dir) }() // reason: best-effort temp cleanup at exit
	testRoot = dir
	return m.Run()
}

// testDir is the folder of one test in testRoot. The cases of a test share it.
func testDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(testRoot, t.Name())
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { removeAll(t, dir) }) // a repeated run (-count) starts empty
	return dir
}
