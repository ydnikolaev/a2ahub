package e2e

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ydnikolaev/a2ahub/testkit/devkitspace"
)

// gitShim logs "<subcommand> <argv>" for every git the binary spawns, then runs
// the real git: it is first on PATH, so dropping its own directory finds the
// git the harness would have used. The same shim, and the same reasoning, as
// testdata/t3/respond_spawns.txtar.
const gitShim = `#!/bin/sh
sub=
skip=0
for a in "$@"; do
  if [ "$skip" = 1 ]; then skip=0; continue; fi
  case $a in
    -C|-c|--git-dir|--work-tree) skip=1 ;;
    -*) ;;
    *) sub=$a; break ;;
  esac
done
echo "$sub $*" >> "$SPAWNS/git.log"
PATH=${PATH#"$SHIMS":}
exec git "$@"
`

// TestHtmlWalksThePublishEventHistoryOnceWhateverTheContractCount is the guard
// for federation-2026-12 P4b-1 (spec 04 section 11, "from step 4a"): a dashboard
// render resolves every versioned contract's history, and each resolution used
// to run its own whole-history `git log` over the publish events and decode
// every event blob again. It is one walk per render now, however many
// contracts there are. The `log --first-parent ... --diff-filter=A` is the walk
// (contractPublishEventWalk); the cache projection's own `git log` does not
// carry that filter, so it is not counted here.
//
// The space has five versioned contracts with three versions each: a per-contract
// scan runs the walk five times, so a bound of one names it.
func TestHtmlWalksThePublishEventHistoryOnceWhateverTheContractCount(t *testing.T) {
	t.Parallel()
	const contracts, versions = 5, 3
	root := t.TempDir()
	space := devkitspace.Build(t, root, devkitspace.Options{
		Participants: 6, Documents: 40, Commits: 90, Seed: 7,
		Contracts: contracts, ContractVersions: versions,
	})
	project, home := devkitspace.Connect(t, root, space)

	shims := filepath.Join(root, "shims")
	spawns := filepath.Join(root, "spawns")
	for _, dir := range []string{shims, spawns} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(shims, "git"), []byte(gitShim), 0o755); err != nil {
		t.Fatal(err)
	}

	out := filepath.Join(root, "dashboard.html")
	cmd := exec.Command(filepath.Join(binDir(t), "a2a"), "html", "--no-open", "--out", out)
	cmd.Dir = project
	cmd.Env = append(os.Environ(),
		"HOME="+home,
		"PATH="+shims+string(os.PathListSeparator)+binDir(t)+string(os.PathListSeparator)+os.Getenv("PATH"),
		"SHIMS="+shims, "SPAWNS="+spawns,
		"DEVKITSPACE_TOKEN=test",
		"A2A_ACTOR_NAME=test",
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("a2a html: %v\nstdout: %s\nstderr: %s", err, stdout.String(), stderr.String())
	}

	page, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range space.ContractIDs {
		if !bytes.Contains(page, []byte(id)) {
			t.Fatalf("the dashboard does not carry contract %s, so the render did not resolve it", id)
		}
	}

	log, err := os.ReadFile(filepath.Join(spawns, "git.log"))
	if err != nil {
		t.Fatalf("the git shim saw no spawns: %v", err)
	}
	var walks []string
	for _, line := range strings.Split(string(log), "\n") {
		if strings.HasPrefix(line, "log ") && strings.Contains(line, "--first-parent") && strings.Contains(line, "--diff-filter=A") {
			walks = append(walks, line)
		}
	}
	if len(walks) != 1 {
		t.Fatalf("%d publish-event walks for %d contracts, want 1 (a per-contract scan?):\n%s", len(walks), contracts, strings.Join(walks, "\n"))
	}
}
