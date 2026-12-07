package devkitspace

import (
	"os/exec"
	"strconv"
	"strings"
	"testing"

	"github.com/ydnikolaev/a2ahub/testkit/gitfixture"
)

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", gitfixture.Args(args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestBuildHitsItsBudgets(t *testing.T) {
	t.Parallel()
	for name, opts := range map[string]Options{
		"devkit": DevkitScale(),
		"nov30":  Nov30Scale(),
		"small":  {Participants: 4, Documents: 40, Commits: 90, Seed: 7},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := Build(t, t.TempDir(), opts)
			if got := gitOut(t, s.OriginDir, "rev-list", "--count", "main"); got != strconv.Itoa(opts.Commits) {
				t.Errorf("commits reachable from main = %s, want %d", got, opts.Commits)
			}
			if s.Commits != opts.Commits {
				t.Errorf("Space.Commits = %d, want %d", s.Commits, opts.Commits)
			}
			docs := gitOut(t, s.OriginDir, "ls-tree", "-r", "--name-only", "main")
			n := 0
			for _, p := range strings.Split(docs, "\n") {
				if strings.Contains(p, "/exchanges/") && strings.HasSuffix(p, ".md") {
					n++
				}
			}
			if n != s.Documents || n < opts.Documents-2 || n > opts.Documents+2 {
				t.Errorf("documents in tree = %d, Space.Documents = %d, want about %d", n, s.Documents, opts.Documents)
			}
			if merges := gitOut(t, s.OriginDir, "rev-list", "--count", "--merges", "main"); merges != strconv.Itoa(s.Merges) {
				t.Errorf("merge commits = %s, want %d", merges, s.Merges)
			}
			if gitOut(t, s.OriginDir, "for-each-ref", "refs/heads") != gitOut(t, s.OriginDir, "for-each-ref", "refs/heads/main") {
				t.Errorf("origin carries a head besides main: %s", gitOut(t, s.OriginDir, "for-each-ref", "refs/heads"))
			}
		})
	}
}

func TestBuildIsDeterministic(t *testing.T) {
	t.Parallel()
	opts := Options{Participants: 6, Documents: 60, Commits: 130, Seed: 11}
	a := Build(t, t.TempDir(), opts)
	b := Build(t, t.TempDir(), opts)
	if ha, hb := gitOut(t, a.OriginDir, "rev-parse", "main"), gitOut(t, b.OriginDir, "rev-parse", "main"); ha != hb {
		t.Errorf("same options built different histories: %s vs %s", ha, hb)
	}
	opts.Seed = 12
	c := Build(t, t.TempDir(), opts)
	if ha, hc := gitOut(t, a.OriginDir, "rev-parse", "main"), gitOut(t, c.OriginDir, "rev-parse", "main"); ha == hc {
		t.Errorf("a different seed built the same history %s", ha)
	}
}

func TestRespondTargetIsAcknowledgedAndAddressedToOwnSystem(t *testing.T) {
	t.Parallel()
	s := Build(t, t.TempDir(), Options{Participants: 5, Documents: 30, Commits: 70, Seed: 3})
	if !strings.HasPrefix(s.RespondTarget, "XW-") {
		t.Fatalf("RespondTarget = %q, want a work_request id", s.RespondTarget)
	}
	files := gitOut(t, s.OriginDir, "ls-tree", "-r", "--name-only", "main")
	var doc string
	for _, p := range strings.Split(files, "\n") {
		if strings.HasSuffix(p, "/"+s.RespondTarget+".md") {
			doc = gitOut(t, s.OriginDir, "show", "main:"+p)
		}
	}
	if !strings.Contains(doc, "to: ["+OwnSystem+"]") {
		t.Errorf("target is not addressed to %s:\n%s", OwnSystem, doc)
	}
	var states []string
	for _, p := range strings.Split(files, "\n") {
		if !strings.Contains(p, "/events/") || !strings.HasSuffix(p, ".yaml") {
			continue
		}
		ev := gitOut(t, s.OriginDir, "show", "main:"+p)
		if strings.Contains(ev, "subject: "+s.RespondTarget+"\n") {
			for _, l := range strings.Split(ev, "\n") {
				if v, ok := strings.CutPrefix(l, "state: "); ok {
					states = append(states, v)
				}
			}
		}
	}
	if got := strings.Join(states, ","); got != "submitted,acknowledged" && got != "acknowledged,submitted" {
		t.Errorf("target events carry states %q, want submitted and acknowledged only", got)
	}
}
