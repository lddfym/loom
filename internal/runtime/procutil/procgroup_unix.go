//go:build !windows

package procutil

import (
	"errors"
	"os/exec"
	"syscall"
	"time"
)

// SetProcessGroup makes the child a process-group leader before it starts, so
// signalling -pid reaches every tool/MCP child it spawns.
func SetProcessGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

func signalGroup(cmd *exec.Cmd, sig syscall.Signal) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, sig)
}

// Terminate sends SIGTERM to the whole group.
func Terminate(cmd *exec.Cmd) { signalGroup(cmd, syscall.SIGTERM) }

// Kill sends SIGKILL to the whole group.
func Kill(cmd *exec.Cmd) { signalGroup(cmd, syscall.SIGKILL) }

// Gone reports whether the group has no members left. A zombie leader still
// counts until reaped by Wait.
func Gone(cmd *exec.Cmd) bool {
	if cmd == nil || cmd.Process == nil {
		return true
	}
	return errors.Is(syscall.Kill(-cmd.Process.Pid, 0), syscall.ESRCH)
}

func waitGone(cmd *exec.Cmd, timeoutMS int) bool {
	if Gone(cmd) {
		return true
	}
	deadline := time.Now().Add(time.Duration(timeoutMS) * time.Millisecond)
	for !Gone(cmd) {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
	return true
}

// Cleanup is called after Wait, even when the leader exited successfully.
func Cleanup(cmd *exec.Cmd) error {
	if Gone(cmd) {
		return nil
	}
	Terminate(cmd)
	if WaitGone(cmd, 2000) {
		return nil
	}
	Kill(cmd)
	if !WaitGone(cmd, 2000) {
		return errors.New("Harness process group still present after shutdown")
	}
	return nil
}
