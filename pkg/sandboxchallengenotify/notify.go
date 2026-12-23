// Package sandboxchallengenotify emails an account when one of its sandbox
// browser sessions reaches a CAPTCHA, and sends it to the notification
// channels the account binds to these alerts, so a person can solve it in
// the live view (ADR-20261202083459 §3). Gregale never solves one. agentd
// records the challenges; meterd runs this notifier. A sandbox session
// belongs to an account, never to an organization, so there are no org
// owners or admins to tell.
package sandboxchallengenotify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/alertchannels"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Challenges is the challenge queue; *agentstore.Store implements it.
type Challenges interface {
	ClaimSandboxBrowserChallenges(ctx context.Context, limit int, lease time.Duration) ([]agentstore.BrowserChallenge, error)
	FinishSandboxBrowserChallenge(ctx context.Context, id, outcome, reason string) error
	RetrySandboxBrowserChallenge(ctx context.Context, id, reason string, delay time.Duration, maxAttempts int) error
	MarkSandboxBrowserChallengeChannelsNotified(ctx context.Context, id string, delivered bool) error
	SandboxBrowserChallengeChannelIDs(ctx context.Context, accountID string) ([]string, error)
}

// ChannelLister reads an account's notification channels; state.Store
// implements it.
type ChannelLister interface {
	ListNotificationChannels(ctx context.Context, accountID string) ([]state.NotificationChannel, error)
}

// ChannelSender delivers a message to notification channels; the alert
// evaluator implements it.
type ChannelSender interface {
	SendToChannels(ctx context.Context, chans []state.NotificationChannel, msg alertchannels.Message, now time.Time) (attempted, delivered int)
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
	// ChannelList and Channels, when both set, send each challenge to the
	// account's bound channels once.
	ChannelList ChannelLister
	Channels    ChannelSender
	Log         *slog.Logger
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
	// A channel that took it now or on an earlier attempt told a person.
	toldByChannel, err := n.notifyChannels(ctx, c)
	if err != nil {
		return n.retry(ctx, c, err)
	}
	toldByChannel = toldByChannel || c.ChannelsDelivered
	if n.Mail == nil || acct.Email == "" || !acct.EmailVerified() {
		if toldByChannel {
			return n.finish(ctx, c, agentstore.BrowserChallengeSent, "no verified email; sent to channels")
		}
		return n.finish(ctx, c, agentstore.BrowserChallengeSkipped, "no verified email")
	}
	subject, body := Message(c)
	switch c.Kind {
	case agentstore.ChallengeKindDesktopHelp:
		subject, body = DesktopHelpMessage(c)
	case agentstore.ChallengeKindBrowserHelp:
		subject, body = BrowserHelpMessage(c)
	}
	if err := n.Mail.SendEmail(ctx, acct.Email, subject, body, "sandbox-browser-challenge-"+c.ID); err != nil {
		if toldByChannel && c.Attempts+1 >= maxAttempts {
			// Out of email attempts, but a channel told a person.
			return n.finish(ctx, c, agentstore.BrowserChallengeSent, "sent to channels; email failed: "+err.Error())
		}
		return n.retry(ctx, c, err)
	}
	return n.finish(ctx, c, agentstore.BrowserChallengeSent, "")
}

// notifyChannels sends a challenge to the account's bound channels once,
// reporting whether any took it. A failed read is an error, so the
// challenge is retried rather than finished without its channels. A send
// is recorded only when one was attempted: with channel delivery off,
// a later attempt tries again. Channels that refused it are not tried
// again, as with approval requests (ADR-20261107140000 §3).
func (n *Notifier) notifyChannels(ctx context.Context, c agentstore.BrowserChallenge) (bool, error) {
	if n.ChannelList == nil || n.Channels == nil || c.ChannelsNotified {
		return false, nil
	}
	ids, err := n.Challenges.SandboxBrowserChallengeChannelIDs(ctx, c.AccountID)
	if err != nil {
		return false, fmt.Errorf("list bound channels: %w", err)
	}
	if len(ids) == 0 {
		return false, nil
	}
	all, err := n.ChannelList.ListNotificationChannels(ctx, c.AccountID)
	if err != nil {
		return false, fmt.Errorf("list channels: %w", err)
	}
	bound := make(map[string]bool, len(ids))
	for _, id := range ids {
		bound[id] = true
	}
	var chans []state.NotificationChannel
	for _, ch := range all {
		if bound[ch.ID] {
			chans = append(chans, ch)
		}
	}
	if len(chans) == 0 {
		return false, nil
	}
	msg := ChannelMessage(c)
	switch c.Kind {
	case agentstore.ChallengeKindDesktopHelp:
		msg = DesktopHelpChannelMessage(c)
	case agentstore.ChallengeKindBrowserHelp:
		msg = BrowserHelpChannelMessage(c)
	}
	attempted, delivered := n.Channels.SendToChannels(ctx, chans, msg, time.Now())
	if attempted == 0 {
		return false, nil
	}
	if err := n.Challenges.MarkSandboxBrowserChallengeChannelsNotified(ctx, c.ID, delivered > 0); err != nil {
		n.log().Warn("sandbox browser challenges: mark channels", "challenge_id", c.ID, "err", err)
	}
	return delivered > 0, nil
}

// ChannelMessage is the alert for channels: the same facts as the email,
// with no token and no page path.
func ChannelMessage(c agentstore.BrowserChallenge) alertchannels.Message {
	site := c.PageOrigin
	if site == "" {
		site = "a page"
	}
	return alertchannels.Message{
		Event: alertchannels.EventFire, RuleName: "Sandbox browser waiting on a CAPTCHA", Severity: "warning",
		Summary: fmt.Sprintf("Sandbox %s reached a CAPTCHA (%s) on %s. Gregale does not solve CAPTCHAs: a person opens the live view "+
			"with `gregale sandbox browser watch %s --control`, solves it and hands back.", c.SandboxID, c.Provider, site, c.SandboxID),
		OccurredAt: c.CreatedAt, DedupKey: "sandbox-browser-challenge-" + c.ID, IdempotencyKey: "sandbox-browser-challenge-channel-" + c.ID,
		Footer: "You receive this because this channel gets CAPTCHA alerts from your Gregale sandbox browsers. Change it with `gregale sandbox browser captcha-channels`.",
	}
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

// DesktopHelpMessage is the email for a desktop agent's help request
// (ADR-20261124075005 amendment 27 §1): which session, what it needs (a
// fixed phrase for its reason word, never the model's text), which site,
// and how to open the interactive live view. It never carries a token.
func DesktopHelpMessage(c agentstore.BrowserChallenge) (string, string) {
	var b strings.Builder
	fmt.Fprintf(&b, "The agent on your Gregale sandbox desktop %s asked a person for help with %s%s at %s.\n\n", c.SandboxID,
		api.SandboxDesktopHelpReasonText(c.Reason), helpSite(c.PageOrigin), c.CreatedAt.UTC().Format("2006-01-02 15:04 MST"))
	b.WriteString("Open the desktop's interactive live view, do what it needs, and leave the view: the agent's mouse and keyboard ")
	b.WriteString("wait while you are in it, and it carries on once you leave.\n\n")
	fmt.Fprintf(&b, "  gregale sandbox session watch %s\n\n", c.SandboxID)
	fmt.Fprintf(&b, "Or open it from an SDK (desktop.stream.getUrl()) or the API (GET /v1/sandboxes/%s/ports/6080).\n\n", c.SandboxID)
	fmt.Fprintf(&b, "You get at most one of these per session every %d minutes.\n", api.SandboxBrowserChallengeNotifyIntervalSec/60)
	return "The agent on your sandbox desktop is asking for help", b.String()
}

// DesktopHelpChannelMessage is the help request for channels: the same
// facts as the email.
func DesktopHelpChannelMessage(c agentstore.BrowserChallenge) alertchannels.Message {
	return alertchannels.Message{
		Event: alertchannels.EventFire, RuleName: "Sandbox desktop agent asking for help", Severity: "warning",
		Summary: fmt.Sprintf("The agent on sandbox desktop %s asked a person for help with %s%s. Open its live view with "+
			"`gregale sandbox session watch %s`, do what it needs and leave the view.", c.SandboxID,
			api.SandboxDesktopHelpReasonText(c.Reason), helpSite(c.PageOrigin), c.SandboxID),
		OccurredAt: c.CreatedAt, DedupKey: "sandbox-browser-challenge-" + c.ID, IdempotencyKey: "sandbox-browser-challenge-channel-" + c.ID,
		Footer: "You receive this because this channel gets CAPTCHA and help alerts from your Gregale sandboxes. Change it with `gregale sandbox browser captcha-channels`.",
	}
}

// BrowserHelpMessage is the email for a browser agent's help request
// (ADR-20261202083459 amendment 1): a desktop's, with the browser's live
// view, where the person takes control and hands it back.
func BrowserHelpMessage(c agentstore.BrowserChallenge) (string, string) {
	var b strings.Builder
	fmt.Fprintf(&b, "The agent using a browser in your Gregale sandbox %s asked a person for help with %s%s at %s.\n\n", c.SandboxID,
		api.SandboxDesktopHelpReasonText(c.Reason), helpSite(c.PageOrigin), c.CreatedAt.UTC().Format("2006-01-02 15:04 MST"))
	b.WriteString("Check that you expect this and that the site is the right one. Then open the live view, take control, do what it needs ")
	b.WriteString("and hand back: the agent waits while you hold control, and carries on after.\n\n")
	fmt.Fprintf(&b, "  gregale sandbox browser watch %s --control\n\n", c.SandboxID)
	fmt.Fprintf(&b, "Or open it from the API (POST /v1/sandboxes/%s/live) or an SDK.\n\n", c.SandboxID)
	fmt.Fprintf(&b, "You get at most one of these per session every %d minutes.\n", api.SandboxBrowserChallengeNotifyIntervalSec/60)
	return "The agent using your sandbox browser is asking for help", b.String()
}

// BrowserHelpChannelMessage is the help request for channels: the same
// facts as the email.
func BrowserHelpChannelMessage(c agentstore.BrowserChallenge) alertchannels.Message {
	return alertchannels.Message{
		Event: alertchannels.EventFire, RuleName: "Sandbox browser agent asking for help", Severity: "warning",
		Summary: fmt.Sprintf("The agent using the browser in sandbox %s asked a person for help with %s%s. If you expect this, open the live view "+
			"with `gregale sandbox browser watch %s --control`, take control, do what it needs and hand back.", c.SandboxID,
			api.SandboxDesktopHelpReasonText(c.Reason), helpSite(c.PageOrigin), c.SandboxID),
		OccurredAt: c.CreatedAt, DedupKey: "sandbox-browser-challenge-" + c.ID, IdempotencyKey: "sandbox-browser-challenge-channel-" + c.ID,
		Footer: "You receive this because this channel gets CAPTCHA and help alerts from your Gregale sandboxes. Change it with `gregale sandbox browser captcha-channels`.",
	}
}

func helpSite(origin string) string {
	if origin == "" {
		return ""
	}
	return " on " + origin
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
