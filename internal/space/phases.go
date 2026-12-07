package space

// PhaseRecorder is told when a stage of a write has finished. The funnel owns
// no clock and prints nothing: a transport hands it a recorder (the CLI's
// per-run phase clock) and decides what to do with the numbers. Mark closes the
// phase named by label; the recorder measures the gap since its previous mark,
// so one Mark per stage keeps the accounting continuous.
//
// It is one method on purpose (consumer-side ISP): the funnel needs to say "this
// stage is done", nothing more.
// PhaseRecorder is part of the public package API.
type PhaseRecorder interface {
	Mark(label string)
}

// noPhases is the recorder a request gets when its caller passed none, so every
// call site marks unconditionally instead of guarding for nil.
type noPhases struct{}

func (noPhases) Mark(string) {}

// phasesOf returns r, or the no-op recorder when r is nil.
func phasesOf(r PhaseRecorder) PhaseRecorder {
	if r == nil {
		return noPhases{}
	}
	return r
}
