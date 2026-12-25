package agents

import (
	"context"
	"log/slog"
	"strings"
	"sync"
)

// conversationWakes wakes the streams open on a conversation when it gets a
// message or a reply (ADR-20261224213000 amendment 1).
type conversationWakes struct {
	mu sync.Mutex
	m  map[string]map[chan struct{}]struct{}
}

// watch returns a channel that receives when conversation id changes, and
// stop to end it. One waiting wake covers every change before it is read.
func (w *conversationWakes) watch(id string) (wake <-chan struct{}, stop func()) {
	id = strings.ToLower(id) // as Postgres writes it
	ch := make(chan struct{}, 1)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.m == nil {
		w.m = map[string]map[chan struct{}]struct{}{}
	}
	if w.m[id] == nil {
		w.m[id] = map[chan struct{}]struct{}{}
	}
	w.m[id][ch] = struct{}{}
	return ch, func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		delete(w.m[id], ch)
		if len(w.m[id]) == 0 {
			delete(w.m, id)
		}
	}
}

func (w *conversationWakes) wake(id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for ch := range w.m[id] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// conversationNudgeSource is the store's notifications of changed
// conversations; without it streams see changes on their polls.
type conversationNudgeSource interface {
	ConversationNudges(ctx context.Context, log *slog.Logger) (<-chan string, error)
}

// RunConversationWakes wakes open conversation streams until ctx ends.
func (h *Handler) RunConversationWakes(ctx context.Context) {
	src, ok := h.Conversations.(conversationNudgeSource)
	if !ok {
		return
	}
	ids, err := src.ConversationNudges(ctx, h.Log)
	if err != nil {
		h.Log.Warn("agents: conversation streams see changes on their polls only", "err", err)
		return
	}
	for id := range ids {
		h.conversationWakes.wake(id)
	}
}
