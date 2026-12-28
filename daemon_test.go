package main

import (
	"errors"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// A notifier that has exited must leave the process table; an unreaped one stays as a zombie,
// and a long-running daemon piled up one per notification.
func TestSpawnReapsExitedProcess(t *testing.T) {
	cmd := exec.Command("true")
	spawn(cmd)
	if cmd.Process == nil {
		t.Fatal("true did not start")
	}
	pid := cmd.Process.Pid
	deadline := time.Now().Add(5 * time.Second)
	for {
		err := syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("pid %d still in the process table after exit (kill: %v)", pid, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
