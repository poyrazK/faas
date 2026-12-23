// adr: 20261218082208
package secretsync

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mail"
	"github.com/onebox-faas/faas/pkg/state"
)

// FailureNoticeAfter is how long a sync fails before its owner is mailed
// (ADR-20261218082208 §6). A disabled sync is mailed at once: it does not
// run again until it has a new token.
const FailureNoticeAfter = 24 * time.Hour

const failureNoticePage = 100

// FailureNotices mails a sync's owner once per failure. The claim in the
// store keeps it to one email across passes and apid replicas; a send that
// fails gives the claim back so the next pass retries it.
type FailureNotices struct {
	Host   Host
	Claims state.SecretSyncFailureNoticeStore
	// Recipients is who is mailed for owner's syncs: the owners of the
	// organization, or the personal account itself, and the org's slug.
	Recipients func(ctx context.Context, owner string) ([]string, string, error)
	// Send mails one recipient account. A recipient that can't be mailed
	// (no email, account closing) is nil, not an error.
	Send    func(ctx context.Context, recipient string, notice mail.SecretSyncFailingNotice) error
	Enabled func() bool
	Log     *slog.Logger
	Now     func() time.Time // time.Now when nil
}

// Run passes every interval until ctx ends.
func (f *FailureNotices) Run(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := f.Pass(ctx); err != nil && ctx.Err() == nil && f.Log != nil {
			f.Log.Error("secret sync failure notice pass failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Pass mails every sync owed a notice. A failure for one sync is logged and
// retried next pass; it does not stop the others.
func (f *FailureNotices) Pass(ctx context.Context) error {
	if f.Claims == nil || f.Send == nil || f.Recipients == nil || (f.Enabled != nil && !f.Enabled()) {
		return nil
	}
	before := f.now().Add(-FailureNoticeAfter)
	after := ""
	for {
		page, err := f.Claims.ListSecretSyncFailureNotices(ctx, before, after, failureNoticePage)
		if err != nil {
			return err
		}
		for _, sync := range page {
			if err := f.notify(ctx, sync, before); err != nil && f.Log != nil {
				f.Log.Warn("secret sync failure notice failed", "sync_id", sync.ID, "err", err)
			}
		}
		if len(page) < failureNoticePage {
			return nil
		}
		after = page[len(page)-1].ID
	}
}

func (f *FailureNotices) notify(ctx context.Context, sync state.SecretSync, before time.Time) error {
	recipients, org, err := f.Recipients(ctx, sync.AccountID)
	if err != nil || len(recipients) == 0 {
		return err
	}
	notice, ok := f.notice(ctx, sync, org)
	if !ok {
		return errors.New("the sync's target is gone")
	}
	at := f.now().UTC().Truncate(time.Microsecond)
	claimed, err := f.Claims.ClaimSecretSyncFailureNotice(ctx, sync.ID, before, at)
	if err != nil || !claimed {
		return err
	}
	var errs []error
	for _, recipient := range recipients {
		if err := f.Send(ctx, recipient, notice); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) == 0 {
		return nil
	}
	// Each send carries an idempotency key, so a retry doesn't mail a
	// recipient who already got it.
	release := f.Claims.ReleaseSecretSyncFailureNotice(context.WithoutCancel(ctx), sync.ID, at)
	return errors.Join(append(errs, release)...)
}

// notice describes the sync by its target's names, never its values.
func (f *FailureNotices) notice(ctx context.Context, sync state.SecretSync, org string) (mail.SecretSyncFailingNotice, bool) {
	n := mail.SecretSyncFailingNotice{Org: org, SyncID: sync.ID, Provider: sync.Provider, Source: sync.SourceRef,
		ErrorCode: sync.LastErrorCode, Disabled: sync.Status == state.SecretSyncDisabled, Since: sync.FailingSince}
	if n.Since.IsZero() {
		n.Since = sync.LastRunAt
	}
	if sync.TargetKind == state.SecretSyncTargetApp {
		app, err := f.Host.Store().AppByID(ctx, sync.AppID)
		if err != nil {
			return n, false
		}
		n.Kind, n.Target, n.Where = "app", app.Slug, sync.Scope
		return n, true
	}
	label := f.Host.SharedLabel(ctx, sync)
	switch label.Kind {
	case api.SecretSyncTargetProjectEnvironment:
		n.Kind, n.Target, n.Where = "project_environment", label.Project, label.Environment
	case api.SecretSyncTargetSecretGroup:
		n.Kind, n.Target = "group", label.Group
	}
	return n, n.Target != ""
}

func (f *FailureNotices) now() time.Time {
	if f.Now != nil {
		return f.Now()
	}
	return time.Now()
}
