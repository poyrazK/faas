package fcvm

import (
	"os"
	"testing"
	"time"
)

// adr: 20261227150000 — a failed read of the gate (here, of a directory) does
// not end it: the VMs of loading volumes wait on its answers.
func TestVolumeGateOutlivesAFailedRead(t *testing.T) {
	dir, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	g := &fanotifyGate{group: dir}
	ended := make(chan struct{})
	go func() { g.serve(); close(ended) }()
	select {
	case <-ended:
		t.Fatal("the gate ended")
	case <-time.After(5 * gateRetryWait):
	}
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("a closed gate goes on")
	}
}
