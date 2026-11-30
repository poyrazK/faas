// adr: 20261107122928 — amendment 10: a weekly email to each billing subject
// listing the apps that would bill less by sleeping while idle or at a
// smaller ram_mb.
package meter

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apphealth"
	"github.com/onebox-faas/faas/pkg/mail"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// IdleSavingDigestUnsubscribePath is apid's one-click unsubscribe route.
const IdleSavingDigestUnsubscribePath = "/v1/email/idle-savings/unsubscribe"

// idleSavingMinMBSeconds is api.IdleSavingDigestMinGBHoursWeek in billed
// MB-seconds.
const idleSavingMinMBSeconds = int64(api.IdleSavingDigestMinGBHoursWeek) * 1024 * 3600

// WithIdleSavingDigest turns on the weekly idle-savings email: apiBaseURL is
// the public API origin its unsubscribe link points at, released the
// idle_saving_digest platform flag. Without both nothing is sent.
func (l *Loop) WithIdleSavingDigest(apiBaseURL string, released func(platformflags.Subject) bool) *Loop {
	l.idleSavingDigestBase, l.idleSavingDigestRelease = apiBaseURL, released
	return l
}

// RunIdleSavingDigestsOnce looks once per ISO week at each released billing
// subject and emails it the apps that would save at least
// api.IdleSavingDigestMinGBHoursWeek; nothing is sent when none would. The
// week is recorded before the send and forgotten when the send fails, so a
// failure is retried on the next tick and the recorded unsubscribe token is
// the delivered one.
func (l *Loop) RunIdleSavingDigestsOnce(ctx context.Context) error {
	digests, ok := l.store.(state.IdleSavingDigestStore)
	if !ok || l.mailer == nil || l.idleSavingDigestRelease == nil || l.idleSavingDigestBase == "" {
		return nil
	}
	now := l.now().UTC()
	week := state.IdleSavingDigestWeek(now)
	if _, err := digests.PruneIdleSavingDigests(ctx, week.AddDate(0, 0, -7*api.IdleSavingDigestRetentionWeeks)); err != nil {
		return fmt.Errorf("meter: idle saving digests: prune: %w", err)
	}
	subjects, err := state.ListBillingResourceAccounts(ctx, l.store)
	if err != nil {
		return fmt.Errorf("meter: idle saving digests: list subjects: %w", err)
	}
	var failed []error
	for _, subject := range subjects {
		if err := l.idleSavingDigest(ctx, digests, subject, week, now); err != nil {
			failed = append(failed, fmt.Errorf("idle saving digest %s: %w", subject.ID, err))
		}
	}
	return errors.Join(failed...)
}

func (l *Loop) idleSavingDigest(ctx context.Context, digests state.IdleSavingDigestStore, subject state.Account, week, now time.Time) error {
	if subject.Status == state.AccountDeletedPending ||
		!l.idleSavingDigestRelease(platformflags.Subject{AccountID: subject.ID, Plan: string(subject.Plan), OrgID: subject.ResourceOrgID}) {
		return nil
	}
	if done, err := digests.IdleSavingDigestRecorded(ctx, subject.ID, week); err != nil || done {
		return err
	}
	if off, err := digests.IdleSavingDigestOptedOut(ctx, subject.ID); err != nil || off {
		return err
	}
	apps, err := state.PlanSubjectApps(ctx, l.store, subject)
	if err != nil {
		return err
	}
	listed := idleSavingApps(ctx, l.store, apps, now)
	if len(listed) == 0 {
		return digests.RecordIdleSavingDigest(ctx, subject.ID, week, state.IdleSavingDigest{})
	}
	to := billingMailTo(ctx, l.store, subject)
	if to == "" {
		return nil // nobody to tell; looked at again on the next tick
	}
	token, err := idleSavingDigestToken()
	if err != nil {
		return err
	}
	if err := digests.RecordIdleSavingDigest(ctx, subject.ID, week, state.IdleSavingDigest{
		AppCount: len(listed), UnsubscribeTokenSHA256: state.IdleSavingDigestTokenHash(token)}); err != nil {
		return err
	}
	unsubscribe := l.idleSavingDigestBase + IdleSavingDigestUnsubscribePath + "?token=" + url.QueryEscape(token)
	subj, body := mail.IdleSavingDigestBody(listed, unsubscribe)
	msg := mail.ApplyMarketingHeaders(mail.Message{To: []string{to}, Subject: subj, TextBody: body,
		MessageID: fmt.Sprintf("%s:idle_savings:%s", subject.ID, week.Format("2006-01-02"))}, unsubscribe)
	if err := l.mailer.Send(ctx, msg); err != nil {
		if ferr := digests.ForgetIdleSavingDigest(ctx, subject.ID, week); ferr != nil {
			return fmt.Errorf("send: %w (forget: %w)", err, ferr)
		}
		return fmt.Errorf("send: %w", err)
	}
	return nil
}

// idleSavingApps lists the apps whose sleep or RAM saving reaches the
// email's minimum, the largest total first, at most
// api.IdleSavingDigestMaxApps.
func idleSavingApps(ctx context.Context, store any, apps []state.App, now time.Time) []mail.IdleSavingApp {
	type listed struct {
		app   mail.IdleSavingApp
		total int64
	}
	var out []listed
	for _, app := range apps {
		s := apphealth.ReadSavings(ctx, store, app, now)
		var item mail.IdleSavingApp
		var total int64
		if s.SleepKnown && s.SleepMBSeconds >= idleSavingMinMBSeconds {
			item.SleepGBHours, item.SleepFix = s.SleepGBHours(), apphealth.SleepFix(s.SleepReason)
			total += s.SleepMBSeconds
		}
		if s.RAMKnown && s.Downsize != nil && s.RAMMBSeconds >= idleSavingMinMBSeconds {
			item.RAMGBHours, item.RAMAdvice = s.RAMGBHours(), s.Downsize.Advice()
			total += s.RAMMBSeconds
		}
		if total == 0 {
			continue
		}
		item.Slug = app.Slug
		out = append(out, listed{item, total})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].total != out[j].total {
			return out[i].total > out[j].total
		}
		return out[i].app.Slug < out[j].app.Slug
	})
	if len(out) > api.IdleSavingDigestMaxApps {
		out = out[:api.IdleSavingDigestMaxApps]
	}
	items := make([]mail.IdleSavingApp, len(out))
	for i, o := range out {
		items[i] = o.app
	}
	return items
}

// idleSavingDigestToken is a fresh one-click unsubscribe token.
func idleSavingDigestToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("unsubscribe token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
