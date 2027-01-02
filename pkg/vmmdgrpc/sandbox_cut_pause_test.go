package vmmdgrpc

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261224160500 — a cutting pause ends the calls it can, does not wait
// past its limit for one whose caller does not read, and is refused, with the
// session open to calls again, while vmmd itself uses the guest.
func TestBeginCuttingPause(t *testing.T) {
	const wait = 50 * time.Millisecond
	ctx := context.Background()

	t.Run("a call that ends", func(t *testing.T) {
		a := newSandboxActivity("sbx", api.PlanPro)
		callCtx, end, ok := a.beginCall(ctx)
		if !ok {
			t.Fatal("call refused")
		}
		go func() { <-callCtx.Done(); end() }()
		if !a.beginCuttingPause(ctx, time.Minute) {
			t.Fatal("refused after its only call ended")
		}
		if _, _, ok := a.beginCall(ctx); ok || a.tryBegin(ctx) {
			t.Fatal("a call began during the pause")
		}
	})
	t.Run("a call that does not return", func(t *testing.T) {
		a := newSandboxActivity("sbx", api.PlanPro)
		callCtx, end, _ := a.beginCall(ctx)
		if !a.beginCuttingPause(ctx, wait) {
			t.Fatal("a cut call held the pause back")
		}
		if callCtx.Err() == nil {
			t.Fatal("the call was not cut")
		}
		end()
		if a.inFlight != 0 || len(a.calls) != 0 {
			t.Fatalf("%d in flight, %d calls left", a.inFlight, len(a.calls))
		}
	})
	t.Run("a caller that leaves during a move's round", func(t *testing.T) {
		a := newSandboxActivity("sbx", api.PlanPro)
		endRound, ok := a.beginRound(ctx, wait)
		if !ok {
			t.Fatal("round refused on an idle session")
		}
		gone, leave := context.WithCancel(ctx)
		leave()
		if a.tryBegin(gone) {
			t.Fatal("a call began during the round")
		}
		endRound()
		if !a.tryBegin(ctx) {
			t.Fatal("refused after the round")
		}
	})
	t.Run("vmmd's own use of the guest", func(t *testing.T) {
		a := newSandboxActivity("sbx", api.PlanPro)
		if !a.tryBegin(ctx) {
			t.Fatal("refused")
		}
		if a.beginCuttingPause(ctx, wait) {
			t.Fatal("paused under vmmd's own call")
		}
		if !a.tryBegin(ctx) {
			t.Fatal("a refused pause left the session closed to calls")
		}
	})
}
