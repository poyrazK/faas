package apidserver

import (
	"context"
	"sync"
)

// startFinalFlusher runs run, a buffer writer that flushes once more when its
// context ends, and returns the stop that ends it and waits for that flush.
//
// The writer does not end with ctx: the telemetry servers still accept rows
// for a moment after it, and a row buffered after the final flush is lost.
// Call stop once those servers have stopped and before the pool closes. A
// writer nobody waited for lost its last interval when the pool closed first
// (2026-12-26: "final flush failed … closed pool"). stop is safe to repeat.
func startFinalFlusher(ctx context.Context, run func(context.Context)) (stop func()) {
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	done := make(chan struct{})
	go func() {
		defer close(done)
		run(runCtx)
	}()
	return sync.OnceFunc(func() {
		cancel()
		<-done
	})
}
