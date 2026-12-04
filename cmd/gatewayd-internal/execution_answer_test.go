package main

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

type blockingAnswerStore struct {
	release chan struct{}
	done    chan string
}

func (s blockingAnswerStore) RecordReleaseEventExecutionAnswer(ctx context.Context, inv state.Invocation, deployment string) error {
	<-s.release
	s.done <- deployment
	return ctx.Err()
}

func TestRecordExecutionAnswerRunsInBackgroundWhileWritersAreFree(t *testing.T) {
	store := blockingAnswerStore{release: make(chan struct{}), done: make(chan string, 2)}
	a := &synthAdapter{answerWriters: make(chan struct{}, 1)}
	ctx, cancel := context.WithCancel(t.Context())

	// A free writer slot: the delivery returns before the write finishes,
	// and the write outlives the delivery's context.
	a.recordExecutionAnswer(ctx, store, state.Invocation{ID: "inv-1"}, "dep-1")
	cancel()

	// Every slot busy: the next delivery records inline.
	inline := make(chan struct{})
	go func() {
		a.recordExecutionAnswer(t.Context(), store, state.Invocation{ID: "inv-2"}, "dep-2")
		close(inline)
	}()
	select {
	case <-inline:
		t.Fatal("delivery with every writer busy returned before its inline write")
	case <-time.After(50 * time.Millisecond):
	}
	close(store.release)
	<-inline
	got := map[string]bool{}
	for range 2 {
		select {
		case d := <-store.done:
			got[d] = true
		case <-time.After(time.Second):
			t.Fatalf("answers recorded = %v, want dep-1 and dep-2", got)
		}
	}
	if !got["dep-1"] || !got["dep-2"] {
		t.Fatalf("answers recorded = %v, want dep-1 and dep-2", got)
	}
}
