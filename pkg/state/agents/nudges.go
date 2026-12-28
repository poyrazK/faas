package agents

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/onebox-faas/faas/pkg/db"
)

// QueuedRunNudges receives as runs are queued, until ctx ends. One waiting
// nudge covers every run queued before it is read.
func (s *Store) QueuedRunNudges(ctx context.Context, log *slog.Logger) (<-chan struct{}, error) {
	notes, err := db.SubscribeWithReconnect(ctx, s.pool, []string{db.NotifyAgentRunQueued}, log)
	if err != nil {
		return nil, fmt.Errorf("listen for queued runs: %w", err)
	}
	out := make(chan struct{}, 1)
	go func() {
		defer close(out)
		for range notes {
			select {
			case out <- struct{}{}:
			default:
			}
		}
	}()
	return out, nil
}

// RunCancelNudges streams the ids of started runs asked to cancel, until ctx
// ends. A full buffer drops one: the run's lease renewal catches up.
func (s *Store) RunCancelNudges(ctx context.Context, log *slog.Logger) (<-chan string, error) {
	return s.SandboxActionNudges(ctx, db.NotifyAgentRunCancelRequested, log)
}

// ConversationNudges streams the ids of conversations that got a message or
// a reply, until ctx ends. A full buffer drops one: a stream's poll catches
// up.
func (s *Store) ConversationNudges(ctx context.Context, log *slog.Logger) (<-chan string, error) {
	return s.SandboxActionNudges(ctx, db.NotifyAgentConversationChanged, log)
}
