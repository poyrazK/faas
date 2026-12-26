package sandboxdata

import (
	"context"
	"sync"
	"testing"
	"time"
)

// TestOneAccountCannotHoldEveryTransfer: an account's transfers take turns,
// so another account's still runs, and one that cannot get a turn is told so.
func TestOneAccountCannotHoldEveryTransfer(t *testing.T) {
	var s transferSlots
	ctx := t.Context()
	if !s.take(ctx, "a", 0) || s.take(ctx, "a", time.Millisecond) {
		t.Fatal("an account runs one transfer")
	}
	if !s.take(ctx, "b", 0) {
		t.Fatal("account a blocked account b")
	}
	if s.take(ctx, "c", time.Millisecond) {
		t.Fatal("more than transfersAtOnce run")
	}
	s.release("b")

	var wg sync.WaitGroup
	got := make(chan bool, accountTransferWaiting)
	for range accountTransferWaiting {
		wg.Go(func() {
			ok := s.take(ctx, "a", time.Minute)
			if ok {
				s.release("a")
			}
			got <- ok
		})
	}
	for {
		s.mu.Lock()
		waiting := s.waiting["a"]
		s.mu.Unlock()
		if waiting == accountTransferWaiting {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if s.take(ctx, "a", time.Minute) {
		t.Fatal("too many of one account wait")
	}
	s.release("a")
	wg.Wait()
	for range accountTransferWaiting {
		if !<-got {
			t.Fatal("a waiting transfer got no turn")
		}
	}

	if !s.take(ctx, "a", 0) {
		t.Fatal("no slot was free")
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if s.take(gone, "a", time.Minute) {
		t.Fatal("a caller that left got a turn")
	}
	if len(s.waiting) != 0 || s.queued != 0 {
		t.Fatalf("%v and %d still wait", s.waiting, s.queued)
	}
}
