//go:build darwin || linux

package space

import (
	"os/exec"
	"syscall"
)

// signalGitStop asks git to exit with SIGTERM, which git handles by removing
// the lock files it holds before it dies (fb-20261204-1f37b6). A process that
// already exited answers os.ErrProcessDone, which exec.Cmd treats as "nothing
// to cancel" and reports the command's own exit status.
func signalGitStop(cmd *exec.Cmd) error {
	return cmd.Process.Signal(syscall.SIGTERM)
}
