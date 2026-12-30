package claude

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"loom/internal/runtime/harness"
)

// A child that closes stdio can outlive a normally exiting leader. Adopt it
// in the test so reaping does not depend on the container's PID 1.
func TestCloseReapsRemainingGroup(t *testing.T) {
	const setChildSubreaper = 36
	if _, _, err := syscall.Syscall6(syscall.SYS_PRCTL, setChildSubreaper, 1, 0, 0, 0, 0); err != 0 {
		t.Skip(err)
	}
	defer syscall.Syscall6(syscall.SYS_PRCTL, setChildSubreaper, 0, 0, 0, 0, 0)
	dir := t.TempDir()
	path := filepath.Join(dir, "cli")
	script := fakeCLI + "sleep 8 </dev/null >/dev/null 2>&1 &\nexit 0\n"
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	adapter, err := New(harness.Spec{Name: "test", Command: path})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conv, err := adapter.Open(ctx, harness.OpenOptions{Cwd: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer conv.Close()
	if _, err = conv.Turn(ctx, harness.TurnRequest{Prompt: "test"}); err != nil {
		t.Fatal(err)
	}
	pid := conv.(*Conversation).p.cmd.Process.Pid
	reaped := make(chan syscall.WaitStatus, 1)
	go func() {
		<-conv.(*Conversation).p.done
		var status syscall.WaitStatus
		for {
			_, err := syscall.Wait4(-pid, &status, 0, nil)
			if err != syscall.EINTR {
				break
			}
		}
		reaped <- status
	}()
	if err = conv.Close(); err != nil {
		t.Error(err)
	}
	if err = syscall.Kill(-pid, 0); err != syscall.ESRCH {
		t.Error("group survived close", err)
	}
	if status := <-reaped; !status.Signaled() || status.Signal() != syscall.SIGTERM {
		t.Errorf("child status %v", status)
	}
}
