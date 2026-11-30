package cli_test

import (
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/cli"
	"github.com/ydnikolaev/a2ahub/internal/fold"
	"github.com/ydnikolaev/a2ahub/internal/space"
	"github.com/ydnikolaev/a2ahub/internal/validate"
)

func renamedManifestForAdapters(previous ...any) space.Manifest {
	return space.Manifest{Participants: []space.Participant{
		{System: "axon", Section: "axon", Status: fold.MembershipMember},
		{System: "gamma", Section: "gamma", Status: fold.MembershipMember, PreviousIDs: previous},
	}}
}

// TestLegalityAdapterJudgesAPreRenameArtifactByItsRealHistoryAndOwner: gamma
// (once beta) cancels a question it submitted as beta. The submit event sits
// under beta/events/, the artifact says `from: beta`, and the actor is gamma:
// the verb is legal only if the history is read from the previous section AND
// the fold is handed current ids. Without the previous id on the manifest the
// same candidate is a stranger's.
func TestLegalityAdapterJudgesAPreRenameArtifactByItsRealHistoryAndOwner(t *testing.T) {
	t.Parallel()
	mirrorDir := t.TempDir()
	writeCommittedEvent(t, mirrorDir, "beta", "2026", "01J8QYK2Z3ABCDEFGHJKMNPQRS", "XQ-beta-20260721-k3f9", fold.TSubmit, "beta")
	candidate := validate.CandidateEvent{
		Subject: "XQ-beta-20260721-k3f9", Transition: fold.TCancel,
		Actor:    validate.Actor{Kind: "agent", Name: "bot", System: "gamma"},
		Envelope: validate.Envelope{ID: "XQ-beta-20260721-k3f9", Kind: "question", From: "beta", To: []string{"axon"}},
	}

	renamed := cli.NewLegalityAdapter(mirrorDir, "gamma", renamedManifestForAdapters("beta"))
	if has, err := renamed.HasCommittedHistory("XQ-beta-20260721-k3f9"); err != nil || !has {
		t.Fatalf("HasCommittedHistory = (%v, %v), want true: the history lives under the previous id's section", has, err)
	}
	verdict, err := renamed.CheckLegality(candidate)
	if err != nil {
		t.Fatalf("CheckLegality: %v", err)
	}
	if verdict != validate.VerdictLegal {
		t.Fatalf("verdict = %v, want VerdictLegal", verdict)
	}

	stranger := cli.NewLegalityAdapter(mirrorDir, "gamma", renamedManifestForAdapters())
	if has, _ := stranger.HasCommittedHistory("XQ-beta-20260721-k3f9"); has {
		t.Fatal("without the previous id, beta's history is not gamma's to read")
	}
}

func TestAdaptersResolveAndOwnPreviousIDs(t *testing.T) {
	t.Parallel()
	manifest := renamedManifestForAdapters("beta")
	resolver := cli.NewMirrorResolver(t.TempDir(), manifest)
	if member, left := resolver.System("beta"); !member || left {
		t.Fatalf("System(beta) = (%v, %v), want a member that has not left", member, left)
	}
	if member, _ := resolver.System("nobody"); member {
		t.Fatal("System(nobody) must stay unknown")
	}
	adapter := cli.NewLegalityAdapter(t.TempDir(), "gamma", manifest)
	if got := adapter.OwnPreviousIDs(); len(got) != 1 || got[0] != "beta" {
		t.Fatalf("OwnPreviousIDs = %v, want [beta]", got)
	}
	if got := cli.NewLegalityAdapter(t.TempDir(), "axon", manifest).OwnPreviousIDs(); len(got) != 0 {
		t.Fatalf("a participant that never renamed owns %v", got)
	}
}
