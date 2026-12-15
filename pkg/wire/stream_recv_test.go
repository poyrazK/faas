package wire_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/wire"
)

// A message that arrives is returned as it came.
func TestRecvUntilDoneReturnsTheMessage(t *testing.T) {
	msg, err := wire.RecvUntilDone(context.Background(), func() (string, error) { return "report", nil })
	if err != nil || msg != "report" {
		t.Fatalf("RecvUntilDone = %q, %v; want report, nil", msg, err)
	}
}

// A Recv blocked on an idle stream no longer holds the handler once the
// drain cancels its context.
func TestRecvUntilDoneEndsWhenTheContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	release := make(chan struct{})
	defer close(release)
	done := make(chan error, 1)
	go func() {
		_, err := wire.RecvUntilDone(ctx, func() (string, error) {
			<-release
			return "", errors.New("stream ended")
		})
		done <- err
	}()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("RecvUntilDone returned %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("RecvUntilDone still blocked after its context ended")
	}
}
