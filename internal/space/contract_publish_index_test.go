package space

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/contract"
	"github.com/ydnikolaev/a2ahub/testkit/gitfixture"
)

// indexFixtureFile is one file a fixture commit adds.
type indexFixtureFile struct {
	mode, path, content string
}

type indexFixtureCommit struct {
	message string
	files   []indexFixtureFile
}

// importIndexFixture writes the commits as one first-parent history through
// `git fast-import` and returns the work clone and its tip.
func importIndexFixture(tb testing.TB, commits []indexFixtureCommit) (repo, anchor string) {
	tb.Helper()
	repo = newContractHistoryRepo(tb)
	var stream bytes.Buffer
	for number, commit := range commits {
		mark := number + 1
		fmt.Fprintf(&stream, "commit refs/heads/main\nmark :%d\ncommitter a-fixture <fixture@a2ahub.invalid> %d +0000\ndata %d\n%s\n",
			mark, 1_700_000_000+mark, len(commit.message), commit.message)
		if mark > 1 {
			fmt.Fprintf(&stream, "from :%d\n", mark-1)
		}
		for _, file := range commit.files {
			fmt.Fprintf(&stream, "M %s inline %s\ndata %d\n%s\n", file.mode, file.path, len(file.content), file.content)
		}
		stream.WriteString("\n")
	}
	cmd := exec.Command("git", gitfixture.Args("fast-import", "--quiet")...)
	cmd.Dir = repo
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=a2a-fixture", "GIT_AUTHOR_EMAIL=fixture@a2ahub.invalid",
		"GIT_COMMITTER_NAME=a2a-fixture", "GIT_COMMITTER_EMAIL=fixture@a2ahub.invalid",
	)
	cmd.Stdin = &stream
	if out, err := cmd.CombinedOutput(); err != nil {
		tb.Fatalf("git fast-import: %v\n%s", err, out)
	}
	contractTestGit(tb, repo, "reset", "-q", "--hard", "main")
	return repo, strings.TrimSpace(contractTestGitOutput(tb, repo, "rev-parse", "HEAD"))
}

func indexEventBody(id, subject, transition, version string) string {
	body := fmt.Sprintf("schema: event/v2\nevent: %s\nspace: test\nsubject: %s\ntransition: %s\nactor: {kind: agent, name: publisher, system: axon}\nat: 2026-08-03T12:00:00Z\n", id, subject, transition)
	if version != "" {
		body += fmt.Sprintf("version: %q\n", version)
	}
	return body
}

// indexEvent is a regular event file in the first system's event directory.
func indexEvent(system, id, subject, transition, version string) indexFixtureFile {
	return indexFixtureFile{
		mode:    "100644",
		path:    fmt.Sprintf("%s/events/2026/%s.yaml", system, id),
		content: indexEventBody(id, subject, transition, version),
	}
}

var indexContracts = []string{"XC-axon-alpha", "XC-axon-bravo", "XC-beta-charlie"}

// indexFixtureCommits is a history with three versioned contracts, two or three
// versions each, interleaved with everything the per-contract scan has to step
// over: another subject's events, a transition that is not a publish, an event
// that does not decode, an escaped spelling of a subject, a versionless
// standing publish, and two contracts publishing in one commit.
func indexFixtureCommits() []indexFixtureCommit {
	return []indexFixtureCommit{
		{"seed", []indexFixtureFile{indexEvent("axon", "01K1A2B3C4D5E6F7G8H9J0K100", "XR-axon-20260801-aaaa", "submit", "")}},
		{"alpha 1.0.0", []indexFixtureFile{indexEvent("axon", "01K1A2B3C4D5E6F7G8H9J0K101", "XC-axon-alpha", "publish", "1.0.0")}},
		{"bravo and charlie 1.0.0", []indexFixtureFile{
			indexEvent("beta", "01K1A2B3C4D5E6F7G8H9J0K103", "XC-beta-charlie", "publish", "1.0.0"),
			indexEvent("axon", "01K1A2B3C4D5E6F7G8H9J0K102", "XC-axon-bravo", "publish", "1.0.0"),
		}},
		{"alpha 1.1.0", []indexFixtureFile{indexEvent("axon", "01K1A2B3C4D5E6F7G8H9J0K104", "XC-axon-alpha", "publish", "1.1.0")}},
		{"undecodable event", []indexFixtureFile{{mode: "100644", path: "axon/events/2026/01K1A2B3C4D5E6F7G8H9J0K105.yaml", content: "subject: [unterminated\n"}}},
		{"escaped subject", []indexFixtureFile{{mode: "100644", path: "axon/events/2026/01K1A2B3C4D5E6F7G8H9J0K106.yaml",
			content: strings.Replace(indexEventBody("01K1A2B3C4D5E6F7G8H9J0K106", "XC-axon-alpha", "publish", "1.2.0"), "XC-axon-alpha", `"XC-axon-\x61lpha"`, 1)}}},
		{"bravo 1.1.0", []indexFixtureFile{indexEvent("axon", "01K1A2B3C4D5E6F7G8H9J0K107", "XC-axon-bravo", "publish", "1.1.0")}},
		{"charlie 1.1.0 and a standing publish of alpha", []indexFixtureFile{
			indexEvent("beta", "01K1A2B3C4D5E6F7G8H9J0K108", "XC-beta-charlie", "publish", "1.1.0"),
			indexEvent("axon", "01K1A2B3C4D5E6F7G8H9J0K109", "XC-axon-alpha", "publish", ""),
		}},
		{"activation of bravo", []indexFixtureFile{indexEvent("axon", "01K1A2B3C4D5E6F7G8H9J0K110", "XC-axon-bravo", "activate", "1.1.0")}},
		{"a document that is not an event", []indexFixtureFile{{mode: "100644", path: "axon/exchanges/XQ-axon-20260801-bbbb.md", content: "subject: XC-axon-alpha\n"}}},
	}
}

// scanForIndexTest runs ONE contract's scan the way a caller does: its own
// batch reader, closed afterwards.
func scanForIndexTest(ctx context.Context, repo, anchor, contractID string, scan func(context.Context, string, string, string, *contractGitBatchReader) ([]contractPublishEvent, error)) (events []contractPublishEvent, err error) {
	reader := newContractGitBatchReader(ctx, repo)
	defer closeContractGitBatchReader(reader, &err)
	return scan(ctx, repo, anchor, contractID, reader)
}

func mustContractGitMemo(ctx context.Context, t *testing.T) *contractGitMemo {
	t.Helper()
	memo := contractGitMemoFrom(ctx)
	if memo == nil {
		t.Fatal("no contract git memo on the context")
	}
	return memo
}

// requireSameScan fails unless the shared index answers contractID exactly as
// the per-contract scan does: same events, same order, same error.
func requireSameScan(t *testing.T, shared context.Context, repo, anchor, contractID string) []contractPublishEvent {
	t.Helper()
	want, wantErr := scanForIndexTest(context.Background(), repo, anchor, contractID, scanContractPublishEventsPerContract)
	got, gotErr := scanForIndexTest(shared, repo, anchor, contractID, scanContractPublishEvents)
	if (wantErr == nil) != (gotErr == nil) || (wantErr != nil && wantErr.Error() != gotErr.Error()) {
		t.Fatalf("%s: shared error = %v, per-contract error = %v", contractID, gotErr, wantErr)
	}
	if wantErr != nil {
		for _, sentinel := range []error{ErrContractUnsafeEntry, ErrContractBoundedResult, ErrContractObjectUnavailable} {
			if errors.Is(wantErr, sentinel) != errors.Is(gotErr, sentinel) {
				t.Fatalf("%s: shared error %v and per-contract error %v disagree on %v", contractID, gotErr, wantErr, sentinel)
			}
		}
		return nil
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s: shared events\n%+v\nwant (per-contract scan)\n%+v", contractID, got, want)
	}
	return got
}

func TestSharedPublishIndexYieldsWhatTheScanPerContractYields(t *testing.T) {
	t.Parallel()

	repo, anchor := importIndexFixture(t, indexFixtureCommits())
	shared := WithContractGitCache(context.Background())

	wantVersions := map[string][]string{
		"XC-axon-alpha":   {"1.0.0", "1.1.0", "1.2.0", ""},
		"XC-axon-bravo":   {"1.0.0", "1.1.0"},
		"XC-beta-charlie": {"1.0.0", "1.1.0"},
	}
	for _, id := range indexContracts {
		events := requireSameScan(t, shared, repo, anchor, id)
		var versions []string
		for _, event := range events {
			versions = append(versions, event.Version)
		}
		// The fixture must actually exercise the index, or equality is vacuous.
		if !reflect.DeepEqual(versions, wantVersions[id]) {
			t.Fatalf("%s versions = %v, want %v", id, versions, wantVersions[id])
		}
	}
	// A subject nobody published, and a contract asked a second time.
	if events := requireSameScan(t, shared, repo, anchor, "XC-axon-absent"); events == nil || len(events) != 0 {
		t.Fatalf("absent subject = %#v, want an empty non-nil list", events)
	}
	requireSameScan(t, shared, repo, anchor, "XC-axon-alpha")

	if got := len(mustContractGitMemo(shared, t).publishIndexes); got != 1 {
		t.Fatalf("memo holds %d indexes, want 1 for one mirror and anchor", got)
	}
}

func TestSharedPublishIndexHandsOutCopies(t *testing.T) {
	t.Parallel()

	repo, anchor := importIndexFixture(t, indexFixtureCommits())
	shared := WithContractGitCache(context.Background())
	first, err := scanForIndexTest(shared, repo, anchor, "XC-axon-alpha", scanContractPublishEvents)
	if err != nil || len(first) == 0 {
		t.Fatalf("first scan = %v, %v", first, err)
	}
	first[0].Version = "tampered"
	copy(first, first[1:]) // shifts the backing array in place
	second, err := scanForIndexTest(shared, repo, anchor, "XC-axon-alpha", scanContractPublishEvents)
	if err != nil {
		t.Fatal(err)
	}
	want, err := scanForIndexTest(context.Background(), repo, anchor, "XC-axon-alpha", scanContractPublishEventsPerContract)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(second, want) {
		t.Fatalf("a caller's edit reached the shared index: %+v, want %+v", second, want)
	}
}

func TestSharedPublishIndexReportsTheSameFirstUnreadableEvent(t *testing.T) {
	t.Parallel()

	oversize := strings.Repeat("x", contract.MaxFileBytes+1)
	for _, tc := range []struct {
		name     string
		bad      indexFixtureFile
		sentinel error
	}{
		{"a symlink in the event directory", indexFixtureFile{mode: "120000", path: "gamma/events/2026/01K1A2B3C4D5E6F7G8H9J0K120.yaml", content: "target"}, ErrContractUnsafeEntry},
		{"an event over the read bound", indexFixtureFile{mode: "100644", path: "gamma/events/2026/01K1A2B3C4D5E6F7G8H9J0K121.yaml", content: oversize}, ErrContractBoundedResult},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			commits := indexFixtureCommits()
			commits = append(commits[:6:6], append([]indexFixtureCommit{{"unrelated bad event", []indexFixtureFile{tc.bad}}}, commits[6:]...)...)
			repo, anchor := importIndexFixture(t, commits)
			shared := WithContractGitCache(context.Background())
			for _, id := range indexContracts {
				requireSameScan(t, shared, repo, anchor, id)
				_, err := scanForIndexTest(shared, repo, anchor, id, scanContractPublishEvents)
				if !errors.Is(err, tc.sentinel) {
					t.Fatalf("%s error = %v, want %v", id, err, tc.sentinel)
				}
			}
			if got := len(mustContractGitMemo(shared, t).publishIndexes); got != 0 {
				t.Fatalf("a failed build left %d indexes in the memo; a failure must never be remembered", got)
			}
		})
	}
}

// scansSpawns runs every indexed contract under ctx and returns the git
// processes started.
func scansSpawns(ctx context.Context, t *testing.T, repo, anchor string) int64 {
	t.Helper()
	counted, spawns := withContractGitSpawnCounter(ctx)
	for _, id := range indexContracts {
		if _, err := scanForIndexTest(counted, repo, anchor, id, scanContractPublishEvents); err != nil {
			t.Fatalf("scan %s: %v", id, err)
		}
	}
	return spawns.Load()
}

func TestSharedPublishIndexWalksTheHistoryOnceForAllContracts(t *testing.T) {
	t.Parallel()

	repo, anchor := importIndexFixture(t, indexFixtureCommits())
	// One scan is a `git log` walk plus the `cat-file --batch` that reads the
	// events: two processes, whatever the number of contracts.
	const perScan = 2
	n := int64(len(indexContracts))
	if got, want := scansSpawns(context.Background(), t, repo, anchor), perScan*n; got != want {
		t.Fatalf("no memo: %d git processes for %d contracts, want %d (one scan each)", got, n, want)
	}
	if got, want := scansSpawns(WithContractGitCache(context.Background()), t, repo, anchor), int64(perScan); got != want {
		t.Fatalf("memo: %d git processes for %d contracts, want %d (one scan in all)", got, n, want)
	}
}

func TestSharedPublishIndexPastTheBudgetFallsBackToTheScanPerContract(t *testing.T) {
	t.Parallel()

	repo, anchor := importIndexFixture(t, indexFixtureCommits())
	// A memo with one byte left cannot keep the index.
	memo := &contractGitMemo{entries: map[string][]byte{}, remaining: 1}
	ctx := context.WithValue(context.Background(), contractGitMemoKey{}, memo)

	for _, id := range indexContracts {
		requireSameScan(t, ctx, repo, anchor, id)
	}
	if len(memo.publishIndexes) != 0 || memo.remaining != 1 {
		t.Fatalf("over-budget index was kept: %d indexes, %d bytes left of 1", len(memo.publishIndexes), memo.remaining)
	}
	if len(memo.publishIndexRefused) != 1 {
		t.Fatalf("refused keys = %d, want the one mirror and anchor", len(memo.publishIndexRefused))
	}

	// After the first contract built (and dropped) the index, every later one
	// is its own scan: the same cost the render paid before the index existed.
	memo = &contractGitMemo{entries: map[string][]byte{}, remaining: 1}
	ctx = context.WithValue(context.Background(), contractGitMemoKey{}, memo)
	n := int64(len(indexContracts))
	if got, want := scansSpawns(ctx, t, repo, anchor), scansSpawns(context.Background(), t, repo, anchor); got != want {
		t.Fatalf("over budget: %d git processes, want %d (the per-contract cost, %d scans)", got, want, n)
	}
}

func TestSharedPublishIndexIsOnlyForAResolvedCommit(t *testing.T) {
	t.Parallel()

	repo, _ := importIndexFixture(t, indexFixtureCommits())
	shared := WithContractGitCache(context.Background())
	// A ref can move while a render runs, so a branch name is never an index
	// key: it is read per contract, with the same answer.
	for _, id := range indexContracts {
		requireSameScan(t, shared, repo, "main", id)
	}
	if got := len(mustContractGitMemo(shared, t).publishIndexes); got != 0 {
		t.Fatalf("memo holds %d indexes for a branch name, want 0", got)
	}
}
