package main

import (
	"context"
	"io"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// Run and Stop both wait for the same process. A sidecar's output is copied
// by os/exec, which hands the copy's result to one waiter only, so two calls
// to cmd.Wait could leave one of them blocked for good: the stop then sat out
// its whole grace period, or the VM never powered off.
func TestSupervisorStopDoesNotRaceRun(t *testing.T) {
	for i := 0; i < 200; i++ {
		sup := &Supervisor{Policy: "no"}
		started := make(chan struct{})
		sup.Start = func() error {
			cmd := exec.Command("sleep", "60")
			cmd.Stdout = io.MultiWriter(io.Discard) // not a file, so os/exec copies
			if err := cmd.Start(); err != nil {
				return err
			}
			sup.lastCmd.Store(cmd)
			close(started)
			return sup.waitCmd(cmd)
		}
		ran := make(chan struct{})
		go func() { _ = sup.Run(); close(ran) }()
		<-started
		stopped := make(chan struct{})
		go func() { _ = sup.Stop(context.Background(), syscall.SIGTERM, time.Minute); close(stopped) }()
		for name, done := range map[string]chan struct{}{"Run": ran, "Stop": stopped} {
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatalf("round %d: %s still waits for a process that ended", i, name)
			}
		}
	}
}
