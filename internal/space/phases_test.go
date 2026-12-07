package space

import (
	"context"
	"slices"
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/host"
	"github.com/ydnikolaev/a2ahub/testkit/spacefixture"
)

// recordingPhases is a hand-written PhaseRecorder; a pointer receiver because
// it accumulates.
type recordingPhases struct{ labels []string }

func (r *recordingPhases) Mark(label string) { r.labels = append(r.labels, label) }

// A submit reports every stage it passes through, in the order it passes
// through them, to the recorder its request carries. The funnel prints nothing
// itself; this is the only way a caller learns where the time went.
func TestFunnelSubmitReportsItsPhasesInOrder(t *testing.T) {
	t.Parallel()

	fx := spacefixture.New(t, "axon")
	l, err := NewLayout("axon")
	if err != nil {
		t.Fatalf("NewLayout: %v", err)
	}
	req := newTestSubmitRequest(fx, "axon", l)
	rec := &recordingPhases{}
	req.Phases = rec

	funnel := NewWriteFunnel(host.NewFakeHost(), nil, testBuild("0.1.0"))
	if _, err := funnel.Submit(context.Background(), req); err != nil {
		t.Fatalf("Submit: %v", err)
	}

	want := []string{
		"prepare-checks", "validate-candidate", "stamp", "validate-final", "freeze",
		"submit-setup", "pr-lookup", "possession", "lock", "local-commit", "push",
		"recovery-probe", "open-pr", "refresh",
	}
	if !slices.Equal(rec.labels, want) {
		t.Fatalf("phases = %v, want %v", rec.labels, want)
	}
}

// A request that carries no recorder is the normal case (every caller that was
// not asked to time); the funnel must not need one.
func TestFunnelSubmitWithoutARecorderStillLands(t *testing.T) {
	t.Parallel()

	fx := spacefixture.New(t, "axon")
	l, err := NewLayout("axon")
	if err != nil {
		t.Fatalf("NewLayout: %v", err)
	}
	req := newTestSubmitRequest(fx, "axon", l)
	if req.Phases != nil {
		t.Fatalf("precondition: request carries a recorder: %v", req.Phases)
	}

	funnel := NewWriteFunnel(host.NewFakeHost(), nil, testBuild("0.1.0"))
	result, err := funnel.Submit(context.Background(), req)
	if err != nil {
		t.Fatalf("Submit without a recorder: %v", err)
	}
	if result.State != WriteStatePendingMerge {
		t.Fatalf("state = %q, want %q", result.State, WriteStatePendingMerge)
	}
}
