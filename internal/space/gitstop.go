package space

import (
	"os/exec"
	"time"
)

// gitStopGrace is how long a git child that was asked to stop (its context
// ended) gets to exit on its own before it is killed (fb-20261204-1f37b6).
//
// exec.CommandContext's default stop is SIGKILL, and git cannot clean up after
// SIGKILL: measured with a 3000-file `checkout -f -B` interrupted ~20 ms in,
// SIGKILL left .git/index.lock behind in 18 of 18 runs, and the next checkout
// then refused with "Unable to create '.../index.lock': File exists" until a
// person deleted it. SIGTERM left it in 0 of 17 runs (signalled 5-200 ms in),
// and git was gone 7-15 ms after the signal: its handler only unlinks the lock
// and temp files it holds and re-raises. Two seconds is two orders of
// magnitude above that on a loaded machine, and it is also the most a stopped
// git can add to a bounded read: after it, the child is SIGKILLed and any
// pipe a grandchild still holds is closed, so Wait can no longer block on it.
const gitStopGrace = 2 * time.Second

// stopGitGracefully makes cmd, created by exec.CommandContext, stop the way a
// lock-taking git needs: a graceful signal when its context ends, and a kill
// only after grace. Every git this package runs in a mirror goes through
// runGitOutput, which calls this with gitStopGrace; tests pass a shorter grace
// to watch the escalation without spending the production one.
func stopGitGracefully(cmd *exec.Cmd, grace time.Duration) {
	cmd.Cancel = func() error { return signalGitStop(cmd) }
	cmd.WaitDelay = grace
}
