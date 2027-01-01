// Package aimodelnotify emails the owner of an account whose monthly
// allowance and prepaid credit for Gregale-supplied AI models run low or run
// out (ADR-20261223123851 amendment 1). meterd runs it.
package aimodelnotify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/aimodels"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Notices is the notice queue; *aimodels.Store implements it.
type Notices interface {
	ClaimBalanceNotices(ctx context.Context, limit int, lease time.Duration) ([]aimodels.BalanceNotice, error)
	FinishBalanceNotice(ctx context.Context, n aimodels.BalanceNotice) error
}

// Accounts finds who to email; state.Store implements it.
type Accounts interface {
	AccountByID(ctx context.Context, id string) (state.Account, error)
}

// Mailer sends one plain-text email; idempotencyKey lets the provider drop
// a retried duplicate.
type Mailer interface {
	SendEmail(ctx context.Context, to, subject, body, idempotencyKey string) error
}

// Outcomes reported to Outcome, one per notice.
const (
	OutcomeSent    = "sent"
	OutcomeSkipped = "skipped"
	OutcomeFailed  = "failed"
)

const (
	perPass = 50
	// lease is also the retry delay of an email that could not be sent.
	lease = 15 * time.Minute
	// Interval is how often Run checks the balances.
	Interval = 2 * time.Minute
)

// Notifier sends the emails.
type Notifier struct {
	Notices  Notices
	Accounts Accounts
	Mail     Mailer
	Log      *slog.Logger
	// Outcome, when set, counts each notice's outcome.
	Outcome func(outcome string)
	// Now is time.Now when nil.
	Now func() time.Time
}

// Run sends due notices every Interval until ctx ends.
func (n *Notifier) Run(ctx context.Context) {
	ticker := time.NewTicker(Interval)
	defer ticker.Stop()
	for {
		if err := n.RunOnce(ctx); err != nil && ctx.Err() == nil {
			n.log().Warn("AI model balance notices: tick failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// RunOnce sends the notices due now.
func (n *Notifier) RunOnce(ctx context.Context) error {
	due, err := n.Notices.ClaimBalanceNotices(ctx, perPass, lease)
	if err != nil {
		return err
	}
	var errs []error
	for _, notice := range due {
		outcome, err := n.deliver(ctx, notice)
		if err != nil {
			errs = append(errs, fmt.Errorf("account %s: %w", notice.AccountID, err))
		}
		if n.Outcome != nil {
			n.Outcome(outcome)
		}
	}
	return errors.Join(errs...)
}

// deliver emails one account. A failure leaves the claim to run out, so the
// notice is due again after lease.
func (n *Notifier) deliver(ctx context.Context, notice aimodels.BalanceNotice) (string, error) {
	outcome := OutcomeSkipped
	acct, err := n.Accounts.AccountByID(ctx, notice.AccountID)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return OutcomeFailed, fmt.Errorf("read account: %w", err)
	}
	if err == nil && acct.Email != "" && acct.EmailVerified() {
		subject, body := Message(notice, n.now())
		key := fmt.Sprintf("ai-model-balance-%s-%s-%d", notice.AccountID, notice.Level, notice.FilledAt.Unix())
		if err := n.Mail.SendEmail(ctx, acct.Email, subject, body, key); err != nil {
			return OutcomeFailed, fmt.Errorf("send: %w", err)
		}
		outcome = OutcomeSent
	}
	if err := n.Notices.FinishBalanceNotice(ctx, notice); err != nil {
		return OutcomeFailed, err
	}
	return outcome, nil
}

// Message is the email: what is left, what happens next and what to do.
func Message(notice aimodels.BalanceNotice, now time.Time) (subject, body string) {
	const what = "Your balance for Gregale's AI models"
	state := "is running low"
	switch {
	case notice.AvailableMillicents == 0:
		state = "is used up"
	case notice.Level == aimodels.LevelOut:
		state = "is almost used up"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s: %s left.\n\n", what, state, dollars(notice.AvailableMillicents))
	if notice.AvailableMillicents == 0 {
		b.WriteString("Your apps' calls to Gregale's models are refused until there is money again. ")
	} else {
		b.WriteString("A call is refused once its longest possible answer costs more than what is left. ")
	}
	b.WriteString("Calls on your own provider keys are not affected.\n\n")
	b.WriteString("To see the balance and add credit:\n\n  gregale ai credit\n\n")
	if notice.AllowanceMillicents > 0 {
		now = now.UTC()
		reset := time.Date(now.Year(), now.Month()+1, 1, 0, 0, 0, 0, time.UTC)
		fmt.Fprintf(&b, "Your plan's monthly allowance of %s starts again on %s (UTC).\n\n", dollars(notice.AllowanceMillicents), reset.Format("January 2"))
	}
	if notice.IntegrationID != "" {
		fmt.Fprintf(&b, "To see which app and model used it:\n\n  gregale ai usage %s\n", notice.IntegrationID)
	}
	return what + " " + state, b.String()
}

// dollars rounds down, so an amount is never overstated.
func dollars(millicents int64) string {
	cents := millicents / api.MillicentsPerCent
	if cents == 0 && millicents > 0 {
		return "less than $0.01"
	}
	return fmt.Sprintf("$%d.%02d", cents/100, cents%100)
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
