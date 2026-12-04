//go:build windows

package space

import "os/exec"

// signalGitStop kills git on windows, where os.Process cannot deliver a
// graceful signal to a console child (os.Interrupt is not implemented there).
// This keeps exec.CommandContext's own default; WaitDelay still bounds the
// wait (fb-20261204-1f37b6).
func signalGitStop(cmd *exec.Cmd) error {
	return cmd.Process.Kill()
}
