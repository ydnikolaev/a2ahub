package mcp

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/fold"
	"github.com/ydnikolaev/a2ahub/internal/space"
	"github.com/ydnikolaev/a2ahub/internal/validate"
)

func renamedManifestForMCP(previous ...any) space.Manifest {
	return space.Manifest{Participants: []space.Participant{
		{System: "axon", Section: "axon", Status: fold.MembershipMember},
		{System: "gamma", Section: "gamma", Status: fold.MembershipMember, PreviousIDs: previous},
	}}
}

// TestLegalityAdapterJudgesAPreRenameArtifactByItsRealHistoryAndOwner is the MCP
// twin of the CLI test of the same name: the two surfaces share the rule
// (space.Manifest.CanonicalEnvelope, cache.CommittedEventsOfOwnSections), and a
// surface that read only the current section would call a re-run of a
// pre-rename submit "new".
func TestLegalityAdapterJudgesAPreRenameArtifactByItsRealHistoryAndOwner(t *testing.T) {
	t.Parallel()
	mirrorDir := t.TempDir()
	dir := filepath.Join(mirrorDir, "beta", "events", "2026")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	event := "schema: event/v1\nevent: 01J8QYK2Z3ABCDEFGHJKMNPQRS\nspace: fixture-space\nsubject: XQ-beta-20260721-k3f9\n" +
		"transition: submit\nactor: {kind: agent, name: bot, system: beta}\nat: 2026-07-21T10:00:00Z\n"
	if err := os.WriteFile(filepath.Join(dir, "01J8QYK2Z3ABCDEFGHJKMNPQRS.yaml"), []byte(event), 0o644); err != nil {
		t.Fatal(err)
	}
	candidate := validate.CandidateEvent{
		Subject: "XQ-beta-20260721-k3f9", Transition: fold.TCancel,
		Actor:    validate.Actor{Kind: "agent", Name: "bot", System: "gamma"},
		Envelope: validate.Envelope{ID: "XQ-beta-20260721-k3f9", Kind: "question", From: "beta", To: []string{"axon"}},
	}

	renamed := NewLegalityAdapter(mirrorDir, "gamma", renamedManifestForMCP("beta"))
	if has, err := renamed.HasCommittedHistory("XQ-beta-20260721-k3f9"); err != nil || !has {
		t.Fatalf("HasCommittedHistory = (%v, %v), want true", has, err)
	}
	verdict, err := renamed.CheckLegality(candidate)
	if err != nil || verdict != validate.VerdictLegal {
		t.Fatalf("CheckLegality = (%v, %v), want VerdictLegal", verdict, err)
	}
	if got := renamed.OwnPreviousIDs(); len(got) != 1 || got[0] != "beta" {
		t.Fatalf("OwnPreviousIDs = %v, want [beta]", got)
	}
	if member, left := NewMirrorResolver(mirrorDir, renamedManifestForMCP("beta")).System("beta"); !member || left {
		t.Fatalf("System(beta) = (%v, %v), want a member that has not left", member, left)
	}
}
