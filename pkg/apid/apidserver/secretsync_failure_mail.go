// adr: 20261218082208
package apidserver

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/apid/secretrotation"
	"github.com/onebox-faas/faas/pkg/apid/secretsync"
	"github.com/onebox-faas/faas/pkg/mail"
	"github.com/onebox-faas/faas/pkg/state"
)

// runtimeConfigSecretSyncFailureEmail turns on the email a sync's owner gets
// when the sync is disabled or has been failing for 24 hours.
const runtimeConfigSecretSyncFailureEmail = "secret_sync_failure_email_enabled"

// secretSyncFailureNoticeInterval is how often apid looks for syncs owed
// the email.
const secretSyncFailureNoticeInterval = 15 * time.Minute

// runSecretSyncFailureNotices mails failing syncs' owners through the
// platform mailer while the runtime flag is on (ADR-20261218082208 §6, the
// path the secret rotation digest uses).
func (s *server) runSecretSyncFailureNotices(ctx context.Context) {
	claims, ok := s.store.(state.SecretSyncFailureNoticeStore)
	if !ok || s.mailer == nil {
		return
	}
	notices := &secretsync.FailureNotices{Host: secretSyncHost{s}, Claims: claims, Log: s.log,
		Recipients: func(ctx context.Context, owner string) ([]string, string, error) {
			return secretrotation.OwnerRecipients(ctx, s.store, owner)
		},
		Send:    s.mailSecretSyncFailing,
		Enabled: func() bool { return s.runtimeBool(runtimeConfigSecretSyncFailureEmail, false) }}
	notices.Run(ctx, secretSyncFailureNoticeInterval)
}

// mailSecretSyncFailing mails one recipient account a sync's failure notice.
// The send's idempotency key is the sync, recipient and failure start, so a
// retried pass never mails twice.
func (s *server) mailSecretSyncFailing(ctx context.Context, recipient string, notice mail.SecretSyncFailingNotice) error {
	acct, err := s.store.AccountByID(ctx, recipient)
	if errors.Is(err, state.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if !digestMailAccountAvailable(acct) {
		return nil
	}
	subject, body, ok := mail.SecretSyncFailingBodyV1(acct.Email, notice)
	if !ok {
		return fmt.Errorf("secret sync failure notice: render for sync %s failed", notice.SyncID)
	}
	return s.sendClaimedDigest(ctx, Message{To: []string{acct.Email}, Subject: subject, TextBody: body,
		MessageID: digestMailKey("secret_sync_failing", notice.SyncID, acct.ID, notice.Since.UTC().Format(time.RFC3339Nano))},
		func(context.Context) error { return nil })
}
