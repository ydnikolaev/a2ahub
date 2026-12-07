package cli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/ydnikolaev/a2ahub/testkit/gitfixture"
	"gopkg.in/yaml.v3"
)

// baseEventsGit runs git in dir with the fixture identity; a failure ends the
// test.
func baseEventsGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", gitfixture.Args(args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=a2a-fixture", "GIT_AUTHOR_EMAIL=fixture@a2ahub.invalid",
		"GIT_COMMITTER_NAME=a2a-fixture", "GIT_COMMITTER_EMAIL=fixture@a2ahub.invalid",
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %v (dir=%s): %v\n%s", args, dir, err, stderr.String())
	}
	return strings.TrimSpace(stdout.String())
}

// baseEventsRepo builds a repository whose HEAD tree holds event documents in
// three sections written in an order unlike their sorted order, plus files the
// reader must leave alone, and returns its path and HEAD commit.
func baseEventsRepo(t *testing.T) (repo, head string, eventPaths []string) {
	t.Helper()
	repo = t.TempDir()
	baseEventsGit(t, repo, "init", "-q", "-b", "main")
	write := func(rel, body string) {
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	event := func(n int, system string) string {
		return fmt.Sprintf("schema: event/v1\nevent: 01J40A7M9P1S3V5W7Y9A1C3F%02d\nspace: loop\nsubject: XQ-axon-20261207-q%03d\ntransition: submit\nactor: {kind: agent, name: bot, system: %s}\nat: 2026-12-07T10:00:00Z\n", n, n, system)
	}
	n := 0
	for _, system := range []string{"gamma", "axon", "beta"} {
		for _, year := range []string{"2026", "2025"} {
			for i := 0; i < 3; i++ {
				n++
				rel := fmt.Sprintf("%s/events/%s/E%02d.yaml", system, year, n)
				write(rel, event(n, system))
				eventPaths = append(eventPaths, rel)
			}
		}
	}
	// Things that must never be read as events.
	write("axon/exchanges/XQ-axon-20261207-q001.md", "---\nid: XQ-axon-20261207-q001\n---\nbody\n")
	write("axon/notes/events.yaml", "not: an event\n") // .yaml, but no /events/ segment
	write("space.yaml", "space: loop\n")
	sort.Strings(eventPaths)
	baseEventsGit(t, repo, "add", ".")
	baseEventsGit(t, repo, "commit", "-q", "-m", "fixture")
	return repo, baseEventsGit(t, repo, "rev-parse", "HEAD"), eventPaths
}

// lifecycleReadBaseEventsPerPath is the reader this one replaced, kept as the
// oracle: one `ls-tree` for the names, then a `git show` per event document.
func lifecycleReadBaseEventsPerPath(ctx context.Context, root, base string, changed map[string]bool) ([]lifecycleEventDoc, error) {
	rawPaths, err := contractGitBounded(ctx, root, maxMirrorEventBytes, "ls-tree", "-r", "-z", "--name-only", base, "--")
	if err != nil {
		return nil, err
	}
	paths := strings.FieldsFunc(string(rawPaths), func(r rune) bool { return r == 0 })
	sort.Strings(paths)
	events := make([]lifecycleEventDoc, 0, len(paths))
	for _, relPath := range paths {
		relPath = filepath.ToSlash(relPath)
		if changed[relPath] || !isEventDocument(relPath) {
			continue
		}
		raw, err := contractGitBounded(ctx, root, maxMirrorEventBytes, "show", base+":"+relPath)
		if err != nil {
			return nil, err
		}
		var event lifecycleEventDoc
		if err := yaml.Unmarshal(raw, &event); err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	return events, nil
}

// The batched reader must return exactly what the per-path reader returned: the
// same documents, in the same order, with the changed paths left out.
func TestLifecycleReadBaseEventsMatchesThePerPathReader(t *testing.T) {
	t.Parallel()
	repo, head, eventPaths := baseEventsRepo(t)

	for _, tc := range []struct {
		name    string
		changed map[string]bool
		want    int
	}{
		{"nothing changed", nil, len(eventPaths)},
		{"two changed paths are excluded", map[string]bool{eventPaths[0]: true, eventPaths[7]: true}, len(eventPaths) - 2},
		{"a changed path that is not in base excludes nothing", map[string]bool{"axon/events/2026/NEW.yaml": true}, len(eventPaths)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			want, err := lifecycleReadBaseEventsPerPath(t.Context(), repo, head, tc.changed)
			if err != nil {
				t.Fatalf("per-path reader: %v", err)
			}
			got, err := lifecycleReadBaseEvents(t.Context(), repo, head, tc.changed)
			if err != nil {
				t.Fatalf("lifecycleReadBaseEvents: %v", err)
			}
			if len(want) != tc.want {
				t.Fatalf("oracle returned %d events, want %d: the fixture no longer exercises the case", len(want), tc.want)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("batched read differs from the per-path read:\n got  %v\n want %v", eventIDs(got), eventIDs(want))
			}
			// The fixture writes gamma's events first, so the event numbers are
			// NOT in path order: the sorted path order is the only way the
			// expected sequence below can come out.
			var wantIDs []string
			for _, path := range eventPaths {
				if tc.changed[path] {
					continue
				}
				wantIDs = append(wantIDs, "01J40A7M9P1S3V5W7Y9A1C3F"+strings.TrimSuffix(strings.TrimPrefix(filepath.Base(path), "E"), ".yaml"))
			}
			if !reflect.DeepEqual(eventIDs(got), wantIDs) {
				t.Fatalf("events are not in sorted path order:\n got  %v\n want %v", eventIDs(got), wantIDs)
			}
		})
	}
}

func eventIDs(events []lifecycleEventDoc) []string {
	ids := make([]string, len(events))
	for i, event := range events {
		ids[i] = event.Event
	}
	return ids
}

// The contract of the old reader at its edges, unchanged: a bad object id is
// refused before git runs, and an undecodable document names its path.
func TestLifecycleReadBaseEventsKeepsItsErrors(t *testing.T) {
	t.Parallel()
	repo, _, _ := baseEventsRepo(t)

	if _, err := lifecycleReadBaseEvents(t.Context(), repo, "not-an-oid", nil); err == nil || !strings.Contains(err.Error(), `"not-an-oid" is not a git object id`) {
		t.Fatalf("bad object id: err = %v, want it to say %q is not a git object id", err, "not-an-oid")
	}

	bad := filepath.Join(repo, "axon", "events", "2026", "Z99.yaml")
	if err := os.WriteFile(bad, []byte("event: [unterminated\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	baseEventsGit(t, repo, "add", ".")
	baseEventsGit(t, repo, "commit", "-q", "-m", "undecodable event")
	next := baseEventsGit(t, repo, "rev-parse", "HEAD")
	_, err := lifecycleReadBaseEvents(t.Context(), repo, next, nil)
	if err == nil || !strings.Contains(err.Error(), "decode merge-base event "+next+":axon/events/2026/Z99.yaml") {
		t.Fatalf("undecodable event: err = %v, want it to name %s:axon/events/2026/Z99.yaml", err, next)
	}
	// The decode error is the reader's own, not wrapped a second time as a
	// read failure of the whole history.
	if !strings.HasPrefix(err.Error(), "cli: decode merge-base event ") {
		t.Fatalf("undecodable event: err = %q, want it to start with %q", err, "cli: decode merge-base event ")
	}
	// The same document is excluded when this PR changes it.
	if _, err := lifecycleReadBaseEvents(t.Context(), repo, next, map[string]bool{"axon/events/2026/Z99.yaml": true}); err != nil {
		t.Fatalf("a changed path must not be read, got %v", err)
	}
}
