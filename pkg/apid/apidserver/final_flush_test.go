package apidserver_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/apid/apidserver"
)

// ADR-20261103113952: a shutdown keeps the analytics rows that arrive until
// the telemetry servers stop, and writes them before the pool closes.
func TestFinalFlusherOutlivesTheRunContextAndIsWaitedFor(t *testing.T) {
	var buffered, written atomic.Int64
	ended := make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	stop := apidserver.StartFinalFlusher(ctx, func(ctx context.Context) {
		<-ctx.Done()
		close(ended)
		time.Sleep(50 * time.Millisecond) // the final write takes a moment
		written.Store(buffered.Load())
	})

	cancel() // SIGTERM
	select {
	case <-ended:
		t.Fatal("the writer made its final flush while the telemetry servers were still accepting rows")
	case <-time.After(50 * time.Millisecond):
	}
	buffered.Add(3) // a row the draining server accepted

	stop()
	if got := written.Load(); got != 3 {
		t.Fatalf("written when stop returned = %d, want 3", got)
	}
	stop() // the deferred call after the explicit one
}
