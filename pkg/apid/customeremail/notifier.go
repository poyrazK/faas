package customeremail

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/internalmail"
)

// Standing notices (ADR-20261209094951 §7): when maild warns or pauses a
// customer for high bounce or complaint rates, apid tells the account owner
// through Gregale's own mail. maild keeps which revision the owner was told
// about, so every apid replica may run the notifier: a replica that loses
// the race re-sends with the same provider idempotency key and maild's
// revision check settles it.

// NoticeInterval is how often the notifier asks maild for new standings.
const NoticeInterval = 5 * time.Minute

// Notifier emails account owners about warned and paused standings.
type Notifier struct {
	Client *Client
	// OwnerEmail returns the account's verified owner address, or "" when
	// the account is gone or has none.
	OwnerEmail func(ctx context.Context, accountID string) (string, error)
	// Send delivers one email with a provider idempotency key.
	Send func(ctx context.Context, to, subject, body, idempotencyKey string) error
}

// RunOnce notifies every pending standing once and returns how many owners
// were emailed.
func (n Notifier) RunOnce(ctx context.Context) (int, error) {
	pending, err := n.Client.UnnotifiedStandings(ctx)
	if err != nil {
		return 0, err
	}
	sent := 0
	var errs []error
	for _, st := range pending {
		ok, err := n.notify(ctx, st)
		if ok {
			sent++
		}
		errs = append(errs, err)
	}
	return sent, errors.Join(errs...)
}

func (n Notifier) notify(ctx context.Context, st internalmail.TenantStanding) (bool, error) {
	accountID, ok := AccountID(st.Namespace)
	if !ok {
		return false, nil
	}
	to, err := n.OwnerEmail(ctx, accountID)
	if err != nil {
		return false, fmt.Errorf("customer email notice %s: %w", st.Namespace, err)
	}
	if to != "" {
		subject, body := StandingNotice(st)
		key := fmt.Sprintf("customer_email_standing:%s:%s:%d", st.Namespace, st.State, st.Revision)
		if err := n.Send(ctx, to, subject, body, key); err != nil {
			return false, fmt.Errorf("customer email notice %s: %w", st.Namespace, err)
		}
	}
	// An account without an owner address is marked too, so it is not
	// retried every pass.
	if err := n.Client.MarkNotified(ctx, st.Namespace, st.Revision); err != nil {
		var refused *Error
		if errors.As(err, &refused) && refused.Code == "standing_revision_changed" {
			return to != "", nil
		}
		return false, fmt.Errorf("customer email notice %s: %w", st.Namespace, err)
	}
	return to != "", nil
}

// StandingNotice is the owner email for a warned or paused standing.
func StandingNotice(st internalmail.TenantStanding) (subject, body string) {
	rate, what := "hard bounces", "emails that could not be delivered because the address does not exist"
	if st.Reason == "complaint_rate" {
		rate, what = "spam complaints", "recipients who reported your email as spam"
	}
	count := st.Bounces
	if st.Reason == "complaint_rate" {
		count = st.Complaints
	}
	var b strings.Builder
	if st.State == api.CustomerEmailStandingPaused {
		subject = "Gregale email sending is paused for your account"
		fmt.Fprintf(&b, "Gregale paused email sending for your account because of a high rate of %s: %d of your last %d emails (%s).\n\n", rate, count, st.Samples, what)
		b.WriteString("New sends are refused and queued email waits. To have sending resumed, reply to this email or contact support with what changed.\n\n")
	} else {
		subject = "Gregale email: high " + rate + " on your account"
		fmt.Fprintf(&b, "Your account's recent email has a high rate of %s: %d of your last %d emails (%s).\n\n", rate, count, st.Samples, what)
		b.WriteString("Sending continues, but your daily limit stops growing, and if the rate keeps rising Gregale will pause sending.\n\n")
	}
	b.WriteString("To bring the rate down:\n")
	b.WriteString("- remove addresses that bounce and stop sending to them;\n")
	b.WriteString("- send only to people who asked for your email;\n")
	b.WriteString("- include a working unsubscribe link where it applies.\n\n")
	b.WriteString("Check your standing with GET /v1/email/usage.\n")
	return subject, b.String()
}
