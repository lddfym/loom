//go:build windows

package procutil

import (
	"os/exec"
	"time"
)

// SetProcessGroup is a no-op on Windows: POSIX process groups do not exist.
func SetProcessGroup(cmd *exec.Cmd) {}

// Terminate kills the direct child. Grandchildren are not chased.
func Terminate(cmd *exec.Cmd) {
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

// Kill kills the direct child.
func Kill(cmd *exec.Cmd) { Terminate(cmd) }

// Gone reports whether the direct child has exited.
func Gone(cmd *exec.Cmd) bool {
	if cmd == nil || cmd.Process == nil {
		return true
	}
	// On Windows Process.Kill is the only portable operation; callers treat a
	// successful Wait as the real signal, so this is a best-effort probe.
	return false
}

func waitGone(cmd *exec.Cmd, timeoutMS int) bool {
	time.Sleep(time.Duration(timeoutMS) * time.Millisecond)
	return true
}

func Cleanup(cmd *exec.Cmd) error { return nil }
