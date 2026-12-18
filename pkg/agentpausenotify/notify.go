// Package agentpausenotify emails the person who connected an agent when
// its failure breaker paused its writes (ADR-20261213183141 §4). meterd runs
// it; apid writes the rows it drains, at most one per connection per
// AgentFailureBreakerNotifyCooldown.
package agentpausenotify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

// Store is what the notifier reads and writes.
type Store interface {
	state.AgentPauseNotificationStore
	AccountByID(ctx context.Context, id string) (state.Account, error)
}

// Mailer sends one plain-text email; idempotencyKey lets the provider drop a
// retried duplicate.
type Mailer interface {
	SendEmail(ctx context.Context, to, subject, body, idempotencyKey string) error
}

// Outcomes reported to Outcome.
const (
	OutcomeSent    = "sent"
	OutcomeSkipped = "skipped"
	OutcomeFailed  = "failed"
	OutcomeRetry   = "retry"
)

const (
	batchSize   = 50
	lease       = 2 * time.Minute
	retryDelay  = time.Minute
	maxAttempts = 5
	// Interval is how often Run looks for due notifications.
	Interval = 15 * time.Second
)

// Notifier delivers agent pause emails.
type Notifier struct {
	Store Store
	Mail  Mailer
	Log   *slog.Logger
	Now   func() time.Time
	// Outcome, when set, counts each notification's outcome.
	Outcome func(outcome string)
}

// Run delivers due notifications every Interval until ctx ends.
func (n *Notifier) Run(ctx context.Context) {
	ticker := time.NewTicker(Interval)
	defer ticker.Stop()
	for {
		if err := n.RunOnce(ctx); err != nil && ctx.Err() == nil {
			n.log().Warn("agent pause notifications: tick failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// RunOnce delivers the notifications due now.
func (n *Notifier) RunOnce(ctx context.Context) error {
	due, err := n.Store.ClaimAgentPauseNotifications(ctx, batchSize, lease)
	if err != nil {
		return fmt.Errorf("claim agent pause notifications: %w", err)
	}
	for _, item := range due {
		outcome := n.deliver(ctx, item)
		if n.Outcome != nil {
			n.Outcome(outcome)
		}
	}
	return nil
}

func (n *Notifier) deliver(ctx context.Context, item state.AgentPauseNotification) string {
	acct, err := n.Store.AccountByID(ctx, item.AccountID)
	if errors.Is(err, state.ErrNotFound) {
		return n.finish(ctx, item, state.AgentPauseNotificationSkipped)
	}
	if err != nil {
		return n.retry(ctx, item, err)
	}
	if acct.Email == "" || !acct.EmailVerified() {
		return n.finish(ctx, item, state.AgentPauseNotificationSkipped)
	}
	subject, body := Message(item)
	if err := n.Mail.SendEmail(ctx, acct.Email, subject, body, "agent-pause-"+item.ID); err != nil {
		return n.retry(ctx, item, err)
	}
	return n.finish(ctx, item, state.AgentPauseNotificationSent)
}

func (n *Notifier) finish(ctx context.Context, item state.AgentPauseNotification, st string) string {
	if err := n.Store.FinishAgentPauseNotification(ctx, item.ID, st, time.Time{}); err != nil {
		n.log().Warn("agent pause notifications: finish", "id", item.ID, "err", err)
	}
	if st == state.AgentPauseNotificationSent {
		return OutcomeSent
	}
	return OutcomeSkipped
}

func (n *Notifier) retry(ctx context.Context, item state.AgentPauseNotification, cause error) string {
	n.log().Warn("agent pause notifications: deliver", "id", item.ID, "key_id", item.KeyID, "attempt", item.Attempts+1, "err", cause)
	st, outcome, at := state.AgentPauseNotificationPending, OutcomeRetry, n.now().Add(retryDelay)
	if item.Attempts+1 >= maxAttempts {
		st, outcome, at = state.AgentPauseNotificationFailed, OutcomeFailed, time.Time{}
	}
	if err := n.Store.FinishAgentPauseNotification(ctx, item.ID, st, at); err != nil {
		n.log().Warn("agent pause notifications: record attempt", "id", item.ID, "err", err)
	}
	return outcome
}

// Message is the email: which agent, why, until when, and how to resume.
// It never carries request or response bodies.
func Message(item state.AgentPauseNotification) (string, string) {
	name := item.AgentName
	if strings.TrimSpace(name) == "" {
		name = "an agent"
	}
	subject := fmt.Sprintf("Gregale paused %s after %d failed writes", name, item.Failures)
	var b strings.Builder
	fmt.Fprintf(&b, "%d writes in a row by %s (connection %s) failed, so Gregale paused its writes until %s.\n\n",
		item.Failures, name, item.KeyID, item.PausedUntil.UTC().Format("2006-01-02 15:04 UTC"))
	fmt.Fprintf(&b, "The last one: %s %s answered %d.\n\n", item.LastMethod, item.LastPath, item.LastStatus)
	b.WriteString("The agent can still read, so it can look at what went wrong. Its writes resume by themselves when the pause ends.\n\n")
	fmt.Fprintf(&b, "See what it did:   gregale mcp connection activity %s\n", item.KeyID)
	fmt.Fprintf(&b, "Resume it now:     gregale mcp connection limits %s --resume\n\n", item.KeyID)
	b.WriteString("You get at most one of these emails per agent an hour.\n")
	return subject, b.String()
}

func (n *Notifier) now() time.Time {
	if n.Now != nil {
		return n.Now()
	}
	return time.Now()
}

func (n *Notifier) log() *slog.Logger {
	if n.Log != nil {
		return n.Log
	}
	return slog.Default()
}
