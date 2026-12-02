// Package sandboxchallengenotify emails an account when one of its sandbox
// browser sessions reaches a CAPTCHA, so a person can solve it in the live
// view (ADR-20261202083459 §3). Gregale never solves one. agentd records the
// challenges; meterd runs this notifier.
package sandboxchallengenotify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Challenges is the challenge queue; *agentstore.Store implements it.
type Challenges interface {
	ClaimSandboxBrowserChallenges(ctx context.Context, limit int, lease time.Duration) ([]agentstore.BrowserChallenge, error)
	FinishSandboxBrowserChallenge(ctx context.Context, id, outcome, reason string) error
	RetrySandboxBrowserChallenge(ctx context.Context, id, reason string, delay time.Duration, maxAttempts int) error
}

// Accounts finds who to email.
type Accounts interface {
	AccountByID(ctx context.Context, id string) (state.Account, error)
}

// Mailer sends one plain-text email; idempotencyKey lets the provider drop
// a retried duplicate.
type Mailer interface {
	SendEmail(ctx context.Context, to, subject, body, idempotencyKey string) error
}

// Outcomes reported to Outcome.
const (
	OutcomeSent    = "sent"
	OutcomeSkipped = "skipped"
	OutcomeFailed  = "failed"
)

const (
	batchSize   = 50
	lease       = 2 * time.Minute
	retryDelay  = time.Minute
	maxAttempts = 5
	// Interval is how often Run looks for due challenges.
	Interval = 15 * time.Second
)

// Notifier delivers challenge emails.
type Notifier struct {
	Challenges Challenges
	Accounts   Accounts
	Mail       Mailer
	Log        *slog.Logger
	// Outcome, when set, counts each challenge's outcome.
	Outcome func(outcome string)
}

// Run delivers due challenges every Interval until ctx ends.
func (n *Notifier) Run(ctx context.Context) {
	ticker := time.NewTicker(Interval)
	defer ticker.Stop()
	for {
		if err := n.RunOnce(ctx); err != nil && ctx.Err() == nil {
			n.log().Warn("sandbox browser challenges: tick failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// RunOnce delivers the challenges due now.
func (n *Notifier) RunOnce(ctx context.Context) error {
	due, err := n.Challenges.ClaimSandboxBrowserChallenges(ctx, batchSize, lease)
	if err != nil {
		return fmt.Errorf("claim sandbox browser challenges: %w", err)
	}
	for _, c := range due {
		n.count(n.deliver(ctx, c))
	}
	return nil
}

func (n *Notifier) deliver(ctx context.Context, c agentstore.BrowserChallenge) string {
	acct, err := n.Accounts.AccountByID(ctx, c.AccountID)
	if errors.Is(err, state.ErrNotFound) {
		return n.finish(ctx, c, agentstore.BrowserChallengeSkipped, "account gone")
	}
	if err != nil {
		return n.retry(ctx, c, err)
	}
	if acct.Email == "" || !acct.EmailVerified() {
		return n.finish(ctx, c, agentstore.BrowserChallengeSkipped, "no verified email")
	}
	subject, body := Message(c)
	if err := n.Mail.SendEmail(ctx, acct.Email, subject, body, "sandbox-browser-challenge-"+c.ID); err != nil {
		return n.retry(ctx, c, err)
	}
	return n.finish(ctx, c, agentstore.BrowserChallengeSent, "")
}

// Message is the email: which session, which site, and how to open the
// live view. It never carries a token or the page's path.
func Message(c agentstore.BrowserChallenge) (string, string) {
	site := c.PageOrigin
	if site == "" {
		site = "a page"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "A browser in your Gregale sandbox %s reached a CAPTCHA (%s) on %s at %s.\n\n", c.SandboxID, c.Provider, site,
		c.CreatedAt.UTC().Format("2006-01-02 15:04 MST"))
	b.WriteString("Gregale does not solve CAPTCHAs. The agent driving the browser waits for a person: open the live view, ")
	b.WriteString("take control, solve it and hand back.\n\n")
	fmt.Fprintf(&b, "  gregale sandbox browser watch %s --control\n\n", c.SandboxID)
	fmt.Fprintf(&b, "Or open it from the API (POST /v1/sandboxes/%s/live) or an SDK.\n\n", c.SandboxID)
	fmt.Fprintf(&b, "You get at most one of these per session every %d minutes.\n", api.SandboxBrowserChallengeNotifyIntervalSec/60)
	return "A browser in your sandbox is waiting on a CAPTCHA", b.String()
}

func (n *Notifier) finish(ctx context.Context, c agentstore.BrowserChallenge, outcome, reason string) string {
	if err := n.Challenges.FinishSandboxBrowserChallenge(ctx, c.ID, outcome, reason); err != nil {
		n.log().Warn("sandbox browser challenges: finish", "challenge_id", c.ID, "err", err)
		return OutcomeFailed
	}
	if outcome == agentstore.BrowserChallengeSent {
		return OutcomeSent
	}
	return OutcomeSkipped
}

func (n *Notifier) retry(ctx context.Context, c agentstore.BrowserChallenge, cause error) string {
	n.log().Warn("sandbox browser challenges: delivery failed", "challenge_id", c.ID, "attempt", c.Attempts+1, "err", cause)
	if err := n.Challenges.RetrySandboxBrowserChallenge(ctx, c.ID, cause.Error(), retryDelay, maxAttempts); err != nil {
		n.log().Warn("sandbox browser challenges: record retry", "challenge_id", c.ID, "err", err)
	}
	return OutcomeFailed
}

func (n *Notifier) count(outcome string) {
	if n.Outcome != nil {
		n.Outcome(outcome)
	}
}

func (n *Notifier) log() *slog.Logger {
	if n.Log != nil {
		return n.Log
	}
	return slog.Default()
}
