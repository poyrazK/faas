package consumersignup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Consumer email notices (ADR-20261209184217 §5): Notices queues one notice
// per consumer for each breaking production deploy, then sends each
// consumer at most one email a UTC day naming the tools that changed.

// ConsumerEmail is one email to a consumer. Headers carry List-Unsubscribe;
// MessageID is the provider's idempotency key, stable for one digest, so a
// retry after a crash does not send twice.
type ConsumerEmail struct {
	To, Subject, Text, MessageID string
	Headers                      map[string]string
}

const (
	noticeQueueBatch  = 100
	noticeClaimBatch  = 100
	noticeClaimLease  = 5 * time.Minute
	noticeSendTimeout = 30 * time.Second
	// A finish that fails after a send is retried this many times, waiting
	// attempt × noticeFinishBackoff between tries.
	noticeFinishAttempts = 4
	noticeFinishBackoff  = 2 * time.Second
	noticeRetention      = 30 * 24 * time.Hour
)

// Notices runs the queue and the sender.
type Notices struct {
	Service  *Service
	Send     func(ctx context.Context, msg ConsumerEmail) error
	Log      *slog.Logger
	Interval time.Duration
	Now      func() time.Time
}

// Run ticks until ctx ends.
func (n *Notices) Run(ctx context.Context) {
	t := time.NewTicker(n.Interval)
	defer t.Stop()
	for {
		if err := n.Tick(ctx); err != nil && ctx.Err() == nil {
			n.Log.Warn("consumer email notices", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Tick queues new notices, sends what is due and prunes finished ones.
func (n *Notices) Tick(ctx context.Context) error {
	store, ok := n.Service.Host.Store().(state.APIConsumerEmailNoticeStore)
	if !ok || n.Send == nil {
		return nil
	}
	now := n.now()
	for {
		queued, err := store.QueueAPIConsumerContractNotices(ctx, noticeQueueBatch)
		if err != nil {
			return err
		}
		if queued < noticeQueueBatch {
			break
		}
	}
	digests, err := store.ClaimAPIConsumerEmailDigests(ctx, now, now.Truncate(24*time.Hour), api.ConsumerEmailsPerAppPerDay,
		noticeClaimBatch, noticeClaimLease)
	if err != nil {
		return err
	}
	var errs []error
	for _, d := range digests {
		if err := n.send(ctx, store, d, now); err != nil {
			errs = append(errs, err)
		}
	}
	if _, err := store.DeleteAPIConsumerEmailNotices(ctx, now.Add(-noticeRetention)); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func (n *Notices) now() time.Time {
	if n.Now != nil {
		return n.Now().UTC()
	}
	return time.Now().UTC()
}

// send mails one digest. A digest the account may no longer send is
// skipped; a failed send keeps its claim until the lease ends, then runs
// again with the same message ID.
func (n *Notices) send(ctx context.Context, store state.APIConsumerEmailNoticeStore, d state.APIConsumerEmailDigest, now time.Time) error {
	ids := make([]string, len(d.Notices))
	for i, notice := range d.Notices {
		ids[i] = notice.ID
	}
	app, err := n.Service.Host.Store().AppByID(ctx, d.AppID)
	if errors.Is(err, state.ErrNotFound) {
		return store.FinishAPIConsumerEmailNotices(ctx, ids, "", now)
	}
	if err != nil {
		return fmt.Errorf("consumer email: app: %w", err)
	}
	// A read error keeps the claim so the digest runs again after the
	// lease; only a real no skips it.
	released, err := n.Service.Host.ServerStatusReleased(ctx, d.AccountID)
	if err != nil {
		return fmt.Errorf("consumer email: release: %w", err)
	}
	if !released {
		return store.FinishAPIConsumerEmailNotices(ctx, ids, "", now)
	}
	name := app.Slug
	if signups, ok := n.Service.Host.Store().(state.APIConsumerSignupStore); ok {
		if set, err := signups.GetAPIConsumerSignupSettings(ctx, d.AccountID, d.AppID); err == nil && set.DisplayName != "" {
			name = set.DisplayName
		}
	}
	unsubscribe, err := n.Service.UnsubscribeURL(app, d.ConsumerID, now)
	if err != nil {
		return fmt.Errorf("consumer email: unsubscribe link: %w", err)
	}
	changelog := n.Service.Host.PublicOrigin() + "/v1/consumer-signup/" + url.PathEscape(app.Slug) + "/listing/page"
	msg := ConsumerEmail{To: d.Email, Subject: name + " changed its tools", Text: noticeText(name, d.Notices, changelog, unsubscribe),
		MessageID: digestMessageID(d.AppID, d.ConsumerID, now), Headers: map[string]string{
			"List-Unsubscribe":      "<" + unsubscribe + ">",
			"List-Unsubscribe-Post": "List-Unsubscribe=One-Click",
		}}
	sendCtx, cancel := context.WithTimeout(ctx, noticeSendTimeout)
	defer cancel()
	if err := n.Send(sendCtx, msg); err != nil {
		return fmt.Errorf("consumer email: send for app %s: %w", d.AppID, err)
	}
	n.Service.Host.Audit(ctx, "api_consumer.email_sent", d.AccountID, map[string]any{"app_id": d.AppID, "consumer_id": d.ConsumerID,
		"notices": len(ids)})
	// The email is out: retry the bookkeeping rather than let the claim
	// lapse and the digest go out again.
	var finishErr error
	for attempt := range noticeFinishAttempts {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return errors.Join(finishErr, ctx.Err())
			case <-time.After(time.Duration(attempt) * noticeFinishBackoff):
			}
		}
		if finishErr = store.FinishAPIConsumerEmailNotices(ctx, ids, msg.MessageID, now); finishErr == nil {
			return nil
		}
	}
	return fmt.Errorf("consumer email: finish after send: %w", finishErr)
}

// digestMessageID is the provider's idempotency key. Each consumer gets at
// most one email per app per UTC day, so the key is that day: a digest
// claimed again after a lost finish, even with notices queued since, is
// not sent twice.
func digestMessageID(appID, consumerID string, now time.Time) string {
	day := now.UTC().Format(time.DateOnly)
	sum := sha256.Sum256([]byte(appID + "," + consumerID + "," + day))
	return "consumer-email-" + hex.EncodeToString(sum[:16])
}

// noticeText is the plain-text body: what changed, where to read more,
// and how to stop these emails.
func noticeText(name string, notices []state.APIConsumerEmailNotice, changelog, unsubscribe string) string {
	var tools []string
	for _, n := range notices {
		for _, t := range n.Tools {
			if !slices.Contains(tools, t) {
				tools = append(tools, t)
			}
		}
	}
	slices.Sort(tools)
	var b strings.Builder
	if len(notices) == 1 {
		fmt.Fprintf(&b, "%s released a change that can break your calls.\n\n", name)
	} else {
		fmt.Fprintf(&b, "%s released %d changes that can break your calls.\n\n", name, len(notices))
	}
	if len(tools) > 0 {
		b.WriteString("Tools that changed or were removed:\n")
		for _, t := range tools {
			fmt.Fprintf(&b, "  - %s\n", t)
		}
	} else {
		b.WriteString("Its resources, prompts or capabilities changed.\n")
	}
	fmt.Fprintf(&b, "\nSee what changed: %s\n\n", changelog)
	fmt.Fprintf(&b, "You get this email because you use %s through Gregale.\nStop these emails: %s\n", name, unsubscribe)
	return b.String()
}
