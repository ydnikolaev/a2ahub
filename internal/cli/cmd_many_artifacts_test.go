// size: medium: the shared devkitspace world (a bare local repo, its mirror, the real land check) takes writes over 200 artifacts through git.
package cli_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ydnikolaev/a2ahub/internal/cli"
	"github.com/ydnikolaev/a2ahub/internal/fold"
	"github.com/ydnikolaev/a2ahub/internal/host"
	"github.com/ydnikolaev/a2ahub/internal/schema"
	"github.com/ydnikolaev/a2ahub/internal/space"
	"github.com/ydnikolaev/a2ahub/internal/validate"
	"github.com/ydnikolaev/a2ahub/testkit/devkitspace"
)

// manyArtifactsWorld is one local space with what a write over it needs. The
// first land it is asked for is refused as interrupted, after the push.
type manyArtifactsWorld struct {
	originDir, mirror string
	manifest          space.Manifest
	legality          *cli.LegalityAdapter
	funnel            *space.WriteFunnel
	hostCfg           cli.SubmitHostConfig
}

func newManyArtifactsWorld(t *testing.T) manyArtifactsWorld {
	t.Helper()
	root := canonicalTempDir(t)
	built := devkitspace.Build(t, root, devkitspace.Options{Participants: 2, Documents: 4, Commits: 8, Seed: 1})
	project, _ := devkitspace.Connect(t, root, built)
	mirror := filepath.Join(project, ".a2a", "cache", "mirrors", built.ID)
	manifest := space.Manifest{Participants: []space.Participant{
		{System: "axon", Status: fold.MembershipMember},
		{System: "sketchdom", Status: fold.MembershipMember},
	}}

	corpus, err := schema.Load()
	if err != nil {
		t.Fatalf("schema.Load: %v", err)
	}
	engine := validate.New(corpus)
	loc, err := host.ParseLocator(built.OriginDir)
	if err != nil {
		t.Fatalf("ParseLocator: %v", err)
	}
	var interrupted atomic.Bool
	land := cli.NewLandCheck(engine)
	local, err := host.Open(loc, host.OpenConfig{LandAuthor: "local:axon", LandCheck: func(ctx context.Context, c host.LandCandidate) (host.LandVerdict, error) {
		if interrupted.CompareAndSwap(false, true) {
			return host.LandVerdict{}, errors.New("interrupted")
		}
		return land(ctx, c)
	}})
	if err != nil {
		t.Fatalf("host.Open: %v", err)
	}
	legality := cli.NewLegalityAdapter(mirror, "axon", manifest)
	validator := cli.NewSubmitValidatorAdapter(engine, "axon", cli.NewMirrorResolver(mirror, manifest), legality)
	return manyArtifactsWorld{
		originDir: built.OriginDir, mirror: mirror, manifest: manifest, legality: legality,
		funnel: space.NewWriteFunnel(local, validator, testBuild("0.1.0")),
		hostCfg: cli.SubmitHostConfig{
			RemoteURL: built.OriginDir, Repo: loc.Repo, BaseBranch: "main",
			CommitAuthorName: "a2a-axon", CommitAuthorEmail: "a2a-axon@a2ahub.invalid",
		},
	}
}

func (w manyArtifactsWorld) refs(t *testing.T, prefix string) []string {
	t.Helper()
	return strings.Fields(spaceGit(t, w.originDir, "for-each-ref", "--format=%(refname)", prefix))
}

// TestWritesOverTwoHundredArtifactsLandOnceAndRetryOnTheSameBranch: a write's
// branch name must stay a legal ref however many artifacts it carries, and it
// is the retry key, so it has to be derived the same way twice. A batch submit
// whose first land is interrupted after the branch is pushed, its retry, then a
// supersede of 200 of the same artifacts, all on one local space.
func TestWritesOverTwoHundredArtifactsLandOnceAndRetryOnTheSameBranch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newManyArtifactsWorld(t)
	staging := canonicalTempDir(t)

	// 201 drafts: the last one is the successor the other 200 are superseded by.
	var ids []string
	args := []string{"--batch"}
	for i := range 201 {
		id := fmt.Sprintf("XQ-axon-20260721-b%03d", i)
		ids = append(ids, id)
		args = append(args, writeQuestionDraft(t, staging, id, "axon", "sketchdom"))
	}
	submit := func() (int, string) {
		cmd := cli.NewSubmitCommand(w.funnel, w.legality, cli.NewNoopPendingMarker(), w.mirror, "fixture-space", "axon", staging, w.hostCfg)
		io, out, errOut := newIO()
		// stderr whole: a failed run ends on its reason, after any timing table.
		return cmd.Run(ctx, args, io), fmt.Sprintf("stdout=%.300s stderr=%s", out.String(), errOut.String())
	}

	if code, said := submit(); code != 1 || !strings.Contains(said, "interrupted") {
		t.Fatalf("first run: code = %d, want the interruption; %s", code, said)
	}
	left := w.refs(t, "refs/heads/a2a")
	if len(left) != 1 {
		t.Fatalf("head branches after the interrupted run = %v, want the one it pushed", left)
	}
	start := time.Now()
	if code, said := submit(); code != 0 {
		t.Fatalf("retry: code = %d; %s", code, said)
	}
	t.Logf("batch submit of %d artifacts: %s", len(ids), time.Since(start).Round(time.Millisecond))
	landed := w.refs(t, "refs/a2a/landed")
	if want := "refs/a2a/landed/" + strings.TrimPrefix(left[0], "refs/heads/"); !slices.Contains(landed, want) {
		t.Fatalf("landed = %v, want the retry to land %s", landed, want)
	}

	supersede := cli.NewSupersedeCommand(w.funnel, w.mirror, "fixture-space", "axon", w.manifest, w.hostCfg, lifecycleActorResolver("agent", "bot"))
	io, out, errOut := newIO()
	start = time.Now()
	if code := supersede.Run(ctx, append(slices.Clone(ids[:200]), "--refs", ids[200]), io); code != 0 {
		t.Fatalf("supersede: code = %d; stdout=%.300s stderr=%s", code, out.String(), errOut.String())
	}
	t.Logf("supersede of 200 artifacts: %s", time.Since(start).Round(time.Millisecond))
	if after := w.refs(t, "refs/a2a/landed"); len(after) != len(landed)+1 {
		t.Fatalf("landed writes after supersede = %v, want exactly one more than %v", after, landed)
	}
}

// TestPendingSubmitMarksEveryArtifactOfTheBatch: a marker is a file named by
// one artifact id. The joined composite names no artifact, and past ten ids it
// is longer than a file name may be.
func TestPendingSubmitMarksEveryArtifactOfTheBatch(t *testing.T) {
	t.Parallel()
	mirrorDir, stagingDir := canonicalTempDir(t), canonicalTempDir(t)
	writeMinimalSpaceYAML(t, mirrorDir)
	ids := []string{"XQ-axon-20260721-m000", "XQ-axon-20260721-m001"}
	args := []string{"--batch"}
	for _, id := range ids {
		args = append(args, writeQuestionDraft(t, stagingDir, id, "axon", "other"))
	}
	pending := &recordingPendingMarker{}
	cmd := cli.NewSubmitCommand(&fakeSubmitFunnel{}, cli.NewLegalityAdapter(mirrorDir, "axon", testManifest()), pending, mirrorDir, "fixture-space", "axon", stagingDir, testHostConfig())
	io, out, errOut := newIO()
	if code := cmd.Run(context.Background(), args, io); code != 0 {
		t.Fatalf("code = %d; stdout=%s stderr=%s", code, out.String(), errOut.String())
	}
	if !slices.Equal(pending.marked, ids) {
		t.Errorf("marked = %v, want one marker for each of %v", pending.marked, ids)
	}
}
