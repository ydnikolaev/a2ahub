package main

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/ydnikolaev/a2ahub/testkit/gitfixture"

	"github.com/ydnikolaev/a2ahub/internal/release"
)

// TestMain hardens this package's own git spawns against git's gc --auto
// grandchild racing a t.TempDir() cleanup's RemoveAll — see
// testkit/gitfixture/gitfixture.go's package doc for the flake this
// prevents. cmd/a2a's own production code has no direct git exec site, but
// a test in this package (mcp_equivalence_test.go's CC-093 suite, and any
// sibling driving runContract in-process) calls space.CloneOrFetch, whose
// git IS a grandchild of this test binary — that's what this hook makes
// safe.
func TestMain(m *testing.M) {
	// A verb that starts os.Executable() starts this test binary when a test
	// reaches it through run(). Without this check that child would run the whole
	// suite again, detached, and the suite would start the next one.
	if len(os.Args) > 1 && !strings.HasPrefix(os.Args[1], "-") {
		fmt.Fprintf(os.Stderr, "this is a test binary, not a2a: refusing %q\n", os.Args[1:])
		os.Exit(2)
	}
	os.Exit(runInTestRoot(m))
}

// testRoot is the one temporary folder this package's shared worlds live in
// (standards/testing-go.md#worlds). TestMain makes it and removes it.
var testRoot string

func runInTestRoot(m *testing.M) int {
	dir, err := os.MkdirTemp("", "a2a-cmd-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "make the test root:", err)
		return 1
	}
	defer func() { _ = os.RemoveAll(dir) }() // reason: best-effort temp cleanup at exit
	testRoot = dir
	return gitfixture.RunTests(m)
}

func TestRun_noSubcommand(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	code := run(nil, &stdout, &stderr)

	if code != 2 {
		t.Fatalf("run(nil) exit code = %d, want 2", code)
	}
	if stdout.Len() != 0 {
		t.Fatalf("run(nil) wrote to stdout: %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), "usage:") {
		t.Fatalf("run(nil) stderr = %q, want usage text", stderr.String())
	}
	if !strings.Contains(stderr.String(), "https://a2ahub.dev/") {
		t.Fatalf("run(nil) stderr = %q, want canonical project site", stderr.String())
	}
}

func TestRun_version(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	code := run([]string{"version"}, &stdout, &stderr)

	if code != 0 {
		t.Fatalf("run(version) exit code = %d, want 0", code)
	}
	// STDOUT IS EXACTLY THE STAMP LINE, and this assertion is the corrected
	// form of one that was wrong for a whole release.
	//
	// It used to demand an empty stderr and then check only that LINE 1 of
	// stdout was the stamp, on the stated belief that "anything parsing this
	// output reads line 1". Nothing does. `internal/release.SelfCheckVersion`
	// — the check `a2a update` runs on a downloaded binary before swapping it
	// in — matches an expression anchored at BOTH ends against the whole of
	// stdout. So when v0.25.0 put the three axes there, this test passed and
	// every installed a2a refused the upgrade as "unparseable version stamp".
	//
	// The report belongs on stderr for exactly that reason, and the parser
	// itself is what this test now applies, rather than a restatement of it.
	out := stdout.String()
	if strings.Count(strings.TrimSuffix(out, "\n"), "\n") != 0 {
		t.Fatalf("run(version) stdout must be exactly the stamp line — every installed a2a matches the WHOLE of it; got:\n%s", out)
	}
	if _, ok := release.ParseVersionStamp(out); !ok {
		t.Fatalf("the updater's own parser rejects run(version) stdout — `a2a update` would abort on it: %q", out)
	}
	// The axes are a human report and they must still be produced, on stderr.
	if !strings.Contains(stderr.String(), "binary") {
		t.Fatalf("run(version) stderr = %q, want the three-axis report", stderr.String())
	}
}

// TestRun_versionAliases pins the two spellings every consumer tries first.
// They are aliases of the same dispatch entry, so the assertion is byte
// equality with `version` — a second implementation is what would drift.
func TestRun_versionAliases(t *testing.T) {
	t.Parallel()

	var canonical bytes.Buffer
	if code := run([]string{"version"}, &canonical, &bytes.Buffer{}); code != 0 {
		t.Fatalf("run(version) exit code = %d", code)
	}
	for _, alias := range []string{"--version", "-v"} {
		var stdout, stderr bytes.Buffer
		code := run([]string{alias}, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("run(%s) exit code = %d, want 0 (stderr=%q)", alias, code, stderr.String())
		}
		if stdout.String() != canonical.String() {
			t.Fatalf("run(%s) differs from run(version):\n%s\n---\n%s", alias, stdout.String(), canonical.String())
		}
	}
}

func TestRun_unknownCommand(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	code := run([]string{"bogus"}, &stdout, &stderr)

	if code != 2 {
		t.Fatalf("run(bogus) exit code = %d, want 2", code)
	}
	if stdout.Len() != 0 {
		t.Fatalf("run(bogus) wrote to stdout: %q", stdout.String())
	}
	want := `unknown command "bogus"`
	if !strings.Contains(stderr.String(), want) {
		t.Fatalf("run(bogus) stderr = %q, want to contain %q", stderr.String(), want)
	}
}

func TestVersionStamp_nonEmpty(t *testing.T) {
	t.Parallel()

	if versionStamp() == "" {
		t.Fatal("versionStamp() is empty")
	}
}

// TestAdvisoryMode is the decision that replaced three hand-placed copies of
// the update advisory. Until 2026-08-22 whether you were told about a release
// depended on which verb you happened to run: `a2a inbox` and `a2a outbox`
// held a copy, `a2a submit` and `a2a notify` did not. An agent asked to send a
// notification was therefore told nothing, and wrote from a stale binary.
//
// Both directions, because either alone is meaningless — "every verb speaks"
// passes for a rule that never suppresses, and "these verbs are silent" passes
// for a rule that never speaks.
func TestAdvisoryMode(t *testing.T) {
	t.Parallel()

	for _, verb := range []string{"submit", "respond", "notify", "sync", "ack", "show", "inbox", "outbox"} {
		render, _ := advisoryMode(verb, nil)
		if !render {
			t.Fatalf("%q must carry the update advisory — this is the class of verb that carried nothing", verb)
		}
	}

	// Each of these owns the subject already; a generic note would duplicate
	// or, for statusline and completion, corrupt a contract.
	for _, verb := range []string{"version", "update", "doctor", "statusline", "completion", "adapt"} {
		render, _ := advisoryMode(verb, nil)
		if render {
			t.Fatalf("%q must NOT get the generic advisory; it reports or is the fix itself", verb)
		}
	}

	for _, args := range [][]string{{"--json"}, {"-json"}, {"--actionable", "--json"}, {"--json=true"}} {
		if _, jsonOut := advisoryMode("inbox", args); !jsonOut {
			t.Fatalf("args %v must select the JSON advisory shape", args)
		}
	}
	if _, jsonOut := advisoryMode("inbox", []string{"--actionable"}); jsonOut {
		t.Fatalf("no --json must select the prose shape")
	}
}

// TestAdvisoryModeSilencesInternalVerbs: `__`-prefixed verbs are the machine
// surface, and their callers assert stderr is empty. The demo-fixture coverage
// test found `a2a __catalog` emitting the update notice the moment the
// advisory began rendering for every verb — a rule on the prefix covers the
// next internal verb without anyone adding it to a list.
func TestAdvisoryModeSilencesInternalVerbs(t *testing.T) {
	t.Parallel()
	for _, verb := range []string{"__catalog", "__anything"} {
		if render, _ := advisoryMode(verb, nil); render {
			t.Fatalf("%q is an internal machine verb and must write nothing to stderr", verb)
		}
	}
	if render, _ := advisoryMode("submit", nil); !render {
		t.Fatal("the prefix rule must not silence ordinary verbs")
	}
}
