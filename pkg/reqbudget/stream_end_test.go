package reqbudget

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A server that restarts ends its streams first: a detached stream ends with
// the WithStreamEnd context, while a request that has not detached keeps
// running until its own context ends (docs/adr/1736).
func TestWithStreamEndEndsOnlyDetachedStreams(t *testing.T) {
	for _, tc := range []struct {
		name   string
		budget bool
	}{{"with a request budget", true}, {"without a request budget", false}} {
		t.Run(tc.name, func(t *testing.T) {
			server, stopServer := context.WithCancel(t.Context())
			defer stopServer()
			end, endStreams := context.WithCancel(server)
			parent := WithStreamEnd(server, end)
			if tc.budget {
				parent = NewContext(parent, Budget{Total: time.Minute, Started: time.Now()})
			}
			stream, detach, cancelStream := WithStream(parent)
			defer cancelStream()
			detach()
			ordinary, _, cancelOrdinary := WithStream(parent)
			defer cancelOrdinary()

			if err := stream.Err(); err != nil {
				t.Fatalf("stream ended before the server ended its streams: %v", err)
			}
			endStreams()
			waitDone(t, stream, "detached stream after endStreams")
			if err := stream.Err(); !errors.Is(err, context.Canceled) {
				t.Fatalf("stream error = %v, want context.Canceled", err)
			}
			select {
			case <-ordinary.Done():
				t.Fatalf("a request that did not detach ended with the streams: %v", ordinary.Err())
			case <-time.After(50 * time.Millisecond):
			}
			stopServer()
			waitDone(t, ordinary, "ordinary request after the server stopped")
		})
	}
}

// A stream that detaches after the server ended its streams ends too.
func TestWithStreamEndEndsAStreamDetachedLate(t *testing.T) {
	end, endStreams := context.WithCancel(t.Context())
	endStreams()
	parent := NewContext(WithStreamEnd(t.Context(), end), Budget{Total: time.Minute, Started: time.Now()})
	stream, detach, cancel := WithStream(parent)
	defer cancel()
	detach()
	waitDone(t, stream, "stream detached after endStreams")
}

func waitDone(t *testing.T, ctx context.Context, what string) {
	t.Helper()
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatalf("%s did not end", what)
	}
}
