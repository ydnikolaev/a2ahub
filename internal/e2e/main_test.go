package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/contract"
	"github.com/ydnikolaev/a2ahub/testkit/childsources"
	"github.com/ydnikolaev/a2ahub/testkit/gitfixture"
)

// builtBinDir holds the directory containing the ONE `a2a` binary TestMain
// builds — every testscript-driven T3 script puts this on $PATH (plan 10
// Placement decision: "testscript drives the BUILT binary via exec, not
// in-process" — cmd/a2a is package main, not importable). A test reaches it
// through binDir, never directly.
var builtBinDir string

// binDir returns the directory holding the built `a2a`, and first declares
// the binary's sources as inputs of the running test: the build is a child
// process, so without this an edit of a package this one does not import
// leaves the result cached and green (testkit/childsources). It is the one
// way to the binary, so a run narrowed to a single test declares them too.
func binDir(tb testing.TB) string {
	tb.Helper()
	root, err := repoRoot()
	if err != nil {
		tb.Fatalf("repoRoot: %v", err)
	}
	if err := childsources.Declare(root); err != nil {
		tb.Fatal(err)
	}
	return builtBinDir
}

// harnessStampedVersion is the ONE source for the version this package
// stamps into the built `a2a` binary (below) — never a repeated literal.
// It is pinned to contract.ContractPublicationFloor itself, not merely
// "some real dotted version": every event/v2-authoring verb this epic
// shipped (`contract activate`, `close --verdict`, `verify --verdict`)
// requires the space's own min_binary_version to be at or above that
// floor (lifecycleEventSchema, internal/cli/cmd_lifecycle.go), and
// space.WriteFunnel's CC-085 guard separately requires the EXEC'D
// BINARY's own version to be at or above the space's floor
// (space/funnel.go) — so a binary stamped below the floor can never
// reach those verbs through this package's real-binary tier at all
// (epic-backlog.md B33). Tying this to the floor constant itself, rather
// than to a new number this file would own alone, keeps both guards
// satisfiable by construction and gives every consumer (this file's own
// -ldflags below, txtar_test.go's Setup, any .txtar assertion) one place
// to read the value instead of five copies of a literal to keep in step.
const harnessStampedVersion = contract.ContractPublicationFloor

// localBinaryName and localBuildCommit describe the SECOND binary TestMain
// builds beside `a2a`: the same source stamped as a `make deliver-install` build
// (-X main.channel=local, D-040), so a script can drive a local build through
// the real executable. It sits in binDir, which every script already has on
// $PATH, so `exec a2a-local ...` reaches it. The commit is a fixed, fake
// 40-hex sha: nothing resolves it, the stamp only has to carry it back.
const (
	localBinaryName  = "a2a-local"
	localBuildCommit = "0123456789abcdef0123456789abcdef01234567"
)

// TestMain builds `a2a` exactly once (the scripts/e2e-authoring-smoke.sh
// idiom: `go build -o $bin ./cmd/a2a`) into a package-level temp directory,
// then runs the rest of this package's tests. The repo root is resolved
// robustly via runtime.Caller (this file's own path, two directories up
// from internal/e2e) rather than assuming the test's cwd — `go test` always
// runs with cwd = the package directory, but resolving from the source
// file's own location is the documented-robust approach the plan's Context
// section names.
func TestMain(m *testing.M) {
	// os.Exit is called exactly once, OUTSIDE runTestMain's own scope, so
	// its deferred temp-dir cleanup always runs (gocritic exitAfterDefer:
	// an os.Exit inside the same scope as the defer would skip it).
	os.Exit(runTestMain(m))
}

func runTestMain(m *testing.M) int {
	// Hardens THIS process's git spawns (and, via txtar_test.go's Setup
	// copying the same GIT_CONFIG_* trio into the testscript env, the
	// exec'd `a2a` binary's own git children too) against git's gc --auto
	// grandchild racing a t.TempDir() cleanup's RemoveAll — see
	// testkit/gitfixture/gitfixture.go's package doc. Called before the go
	// build below so the build subprocess (which inherits os.Environ())
	// sees it as well, though that subprocess itself never spawns git.
	gitfixture.HardenEnv()

	// A `go test -list` subprocess proves that a manifest's TestName still
	// exists; it executes no tests and therefore needs no black-box artifact.
	// Skipping the build here turns N reference checks from N linker runs into
	// one cheap package listing, without weakening what `-list` proves.
	if testListRequested(os.Args[1:]) {
		return m.Run()
	}

	root, err := repoRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, "internal/e2e: TestMain: resolve repo root:", err)
		return 1
	}

	// buildLocalBinary builds ./cmd/a2a stamped as a local delivery build into
	// dir/a2a-local. It returns 0 on success, else the exit code TestMain should
	// return. The compile is shared with the main build through the Go build
	// cache, so this costs one more link. A closure here, not a helper, so the
	// build stays inside the TestMain path the worlds check reads.
	buildLocalBinary := func(root, dir string) int {
		ldflags := "-X main.version=" + harnessStampedVersion + " -X main.commit=" + localBuildCommit + " -X main.channel=local"
		cmd := exec.Command("go", "build", "-buildvcs=false", "-ldflags", ldflags, "-o", filepath.Join(dir, localBinaryName), "./cmd/a2a")
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "GOWORK=off")
		if out, err := cmd.CombinedOutput(); err != nil {
			fmt.Fprintf(os.Stderr, "internal/e2e: TestMain: go build %s: %v\n%s\n", localBinaryName, err, out)
			return 1
		}
		return 0
	}

	if supplied := os.Getenv("A2A_VERIFY_BINARY"); supplied != "" {
		if code := checkSuppliedBinary(supplied); code != 0 {
			return code
		}
		builtBinDir = filepath.Dir(supplied)
		if code := buildLocalBinary(root, builtBinDir); code != 0 {
			return code
		}
		return m.Run()
	}

	dir, err := os.MkdirTemp("", "a2a-e2e-bin-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, "internal/e2e: TestMain: mkdir temp:", err)
		return 1
	}
	defer func() { _ = os.RemoveAll(dir) }()

	bin := filepath.Join(dir, "a2a")
	// -ldflags stamps a real dotted version (cmd/a2a/main.go's own default
	// is the literal string "dev", which doctorCheckVersions cannot parse
	// as a semver) — harnessStampedVersion (above), so this file and every
	// .txtar assertion that names the stamp read the identical value.
	// This is a synthetic test artifact with an explicit version; VCS stamps
	// add no assertion and Go 1.26 resolves them through a writable module
	// stat cache. Keep the shared GOMODCACHE a read-only input in sandboxes.
	cmd := exec.Command("go", "build", "-buildvcs=false", "-ldflags", "-X main.version="+harnessStampedVersion, "-o", bin, "./cmd/a2a")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "internal/e2e: TestMain: go build ./cmd/a2a: %v\n%s\n", err, out)
		return 1
	}

	builtBinDir = dir
	if code := buildLocalBinary(root, dir); code != 0 {
		return code
	}
	return m.Run()
}

// checkSuppliedBinary validates the shared A2A_VERIFY_BINARY and returns 0, else
// the exit code TestMain should return.
func checkSuppliedBinary(supplied string) int {
	info, statErr := os.Stat(supplied)
	if statErr != nil {
		fmt.Fprintln(os.Stderr, "internal/e2e: TestMain: shared A2A_VERIFY_BINARY:", statErr)
		return 1
	}
	if !info.Mode().IsRegular() || info.Mode()&0o111 == 0 {
		fmt.Fprintln(os.Stderr, "internal/e2e: TestMain: shared A2A_VERIFY_BINARY is not an executable regular file:", supplied)
		return 1
	}
	return 0
}

func testListRequested(args []string) bool {
	for _, arg := range args {
		if arg == "-test.list" || strings.HasPrefix(arg, "-test.list=") {
			return true
		}
	}
	return false
}

// repoRoot resolves the product repo root from this source file's own
// location (internal/e2e/main_test.go -> ../.. is the repo root).
func repoRoot() (string, error) {
	// `go test` runs in the package directory; the kit's -trimpath leaves
	// runtime.Caller a module-relative path no stat can open.
	root := filepath.Join("..", "..")
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(filepath.Join(abs, "go.mod")); err != nil {
		return "", fmt.Errorf("resolved root %s has no go.mod: %w", abs, err)
	}
	return abs, nil
}
