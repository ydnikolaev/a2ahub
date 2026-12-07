package cache

import "context"

// PhaseRecorder is told when a stage of a read finishes. The cold rebuild owns
// no clock and prints nothing: the transport that wants a breakdown hands a
// recorder in through the context (WithPhases) and decides what to do with the
// numbers. Mark closes the phase named by label; the recorder measures the gap
// since its previous mark.
//
// It rides the context rather than the Store because Store methods are reached
// through consumer-side interfaces in several transports whose signatures are
// not this package's to change, and a recorder is per-invocation, not per-Store.
// PhaseRecorder is part of the public package API.
type PhaseRecorder interface {
	Mark(label string)
}

type phasesKey struct{}

// WithPhases returns ctx carrying r; a read made with it reports its stages to r.
// WithPhases is part of the public package API.
func WithPhases(ctx context.Context, r PhaseRecorder) context.Context {
	if r == nil {
		return ctx
	}
	return context.WithValue(ctx, phasesKey{}, r)
}

// noPhases is the recorder a read gets when its caller passed none.
type noPhases struct{}

func (noPhases) Mark(string) {}

// phasesFrom returns the recorder carried by ctx, or the no-op one.
func phasesFrom(ctx context.Context) PhaseRecorder {
	if r, ok := ctx.Value(phasesKey{}).(PhaseRecorder); ok {
		return r
	}
	return noPhases{}
}

// PhasesFrom returns the recorder carried by ctx, or a no-op one, so a package
// that composes a read over this store (the dashboard assemble) can name its
// own stages on the same recorder the cold rebuild reports to.
// PhasesFrom is part of the public package API.
func PhasesFrom(ctx context.Context) PhaseRecorder { return phasesFrom(ctx) }
