package gitfixture

// This file is the SSOT for making Go's test cache see what a CHILD process of
// a test reads from this module.
//
// `go test` answers "(cached)" when nothing the test read has changed, and it
// learns what the test read from a log the test PROCESS writes: every file it
// opens or stats inside the module, every directory it lists, every variable
// it reads. A child process writes no such log. A test that runs
// `go build ./cmd/a2a` and asserts on the binary therefore depends on the
// whole binary while its key names only the packages the test imports, and an
// edit anywhere else leaves it cached and green over a binary nobody ran.
//
// DeclareSources closes that gap: the test process itself opens every source
// the child reads, so each one is an input of the cached result.
//
// The log starts inside m.Run, so a read made in TestMain before it is not
// recorded. Call DeclareSources from inside a test, at the point that hands the
// child or its output to that test: then a run narrowed by -run or -short
// declares the sources exactly when it uses them.

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"
)

// sourceRoots are the module's directories a build of ./cmd/a2a, or of any
// package's test binary, reads: Go files, test files and embedded files. They
// are walked whole, because a root too wide only costs a cache miss.
//
// They are named, not found by listing the module root: a listing records the
// stat of every entry of the root, .git and .artifacts too, and those change
// on every run. TestSourcesCoverWhatGoReads asks `go list` and fails when a
// package outside these roots becomes an input.
var sourceRoots = []string{"cmd", "internal", "releasenotes", "schemas", "skill", "space-template", "testkit"}

// privateGoRoots are the Go roots the public copy of this repository does not
// carry: publishing strips what scripts/lib/strip-set.txt lists, docs/ among
// it. Only these roots may be absent; a missing root outside this list is an
// error, so that a renamed directory cannot shrink a scan in silence.
var privateGoRoots = []string{"docs/runbooks"}

// goRoots are the directories that hold the module's Go files: the source
// roots, and those that hold programs outside the binary.
var goRoots = slices.Concat(sourceRoots, privateGoRoots, []string{"scripts"})

// moduleFiles pin the third-party half of the build.
var moduleFiles = []string{"go.mod", "go.sum"}

// suppliedBinaryEnv names the prebuilt `a2a` some tests take instead of
// building their own. Its path is outside what the cache rechecks, so its
// CONTENT is declared as the sources it was built from, and the choice itself
// by reading the variable here, inside the log.
const suppliedBinaryEnv = "A2A_VERIFY_BINARY"

var (
	sourcesMu     sync.Mutex
	declaredRoots = map[string]error{}
)

// DeclareSources records every source under the module root that a child
// `go build`, `go run` or `go test` reads as an input of the running test. The
// first call for a root does the work; later ones return its result.
func DeclareSources(root string) error {
	sourcesMu.Lock()
	defer sourcesMu.Unlock()
	if err, done := declaredRoots[root]; done {
		return err
	}
	os.Getenv(suppliedBinaryEnv)
	_, err := openSources(os.DirFS(root))
	declaredRoots[root] = err
	return err
}

// openSources opens every module file and every file below the source roots,
// and returns their slash paths. Listing a directory records the names in it,
// so an added or removed file counts too.
func openSources(module fs.FS) ([]string, error) {
	var opened []string
	touch := func(name string) error {
		f, err := module.Open(name)
		if err != nil {
			return fmt.Errorf("gitfixture: declare sources: %w", err)
		}
		opened = append(opened, name)
		if err := f.Close(); err != nil {
			return fmt.Errorf("gitfixture: close %s: %w", name, err)
		}
		return nil
	}
	for _, name := range moduleFiles {
		if err := touch(name); err != nil {
			return nil, err
		}
	}
	for _, dir := range sourceRoots {
		err := fs.WalkDir(module, dir, func(name string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			return touch(name)
		})
		if err != nil {
			return nil, fmt.Errorf("gitfixture: walk %s: %w", dir, err)
		}
	}
	return opened, nil
}

// GoFiles returns the slash path of every Go file of the module, tests
// included and testdata left out, for a test that scans the source. It walks
// named directories for the reason sourceRoots gives: a scan that lists the
// module root reads .git and .artifacts, and is never answered from the cache.
func GoFiles(root string) ([]string, error) {
	return goFiles(os.DirFS(root), goRoots)
}

func goFiles(module fs.FS, dirs []string) ([]string, error) {
	var found []string
	for _, dir := range dirs {
		if slices.Contains(privateGoRoots, dir) {
			// Any other stat error is left for the walk below to return.
			if _, err := fs.Stat(module, dir); errors.Is(err, fs.ErrNotExist) {
				continue
			}
		}
		err := fs.WalkDir(module, dir, func(name string, entry fs.DirEntry, err error) error {
			switch {
			case err != nil:
				return err
			case entry.IsDir() && name != dir && notSource(entry.Name()):
				return fs.SkipDir
			case !entry.IsDir() && strings.HasSuffix(name, ".go"):
				found = append(found, name)
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("gitfixture: walk %s: %w", dir, err)
		}
	}
	return found, nil
}

// notSource reports a directory that holds no source of this module: the go
// command skips a dot directory and testdata too, and .a2a is a live cache
// with a second, older copy of this repository inside it.
func notSource(dir string) bool {
	return strings.HasPrefix(dir, ".") || dir == "testdata" || dir == "node_modules" || dir == "vendor"
}
