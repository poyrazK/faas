package apidserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/secretrotation"
	"github.com/onebox-faas/faas/pkg/mail"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

// Weekly account digests sent through the platform mailer.
//
// The secret rotation digest (ADR-20261205144951) and the managed Postgres
// awake notice (ADR-20261125231222) were built on the internal mail outbox,
// which only maild delivers. Production sends Gregale's own mail through the
// platform mailer (FAAS_MAIL_TRANSPORT=resend) and runs no maild, so a
// digest queued there was never delivered. Amendments 2026-12-10: when the
// outbox is off apid claims the week's notice in its store, sends through
// the platform mailer, and gives the claim back if the send fails, so the
// next pass retries it and a second apid never mails it twice.

// digestMailAccountAvailable is the outbox's rule for these notices: an
// active, past-due or suspended account that is not being deleted.
func digestMailAccountAvailable(acct state.Account) bool {
	switch acct.Status {
	case state.AccountActive, state.AccountPastDue, state.AccountSuspended:
		return acct.DeletionRequestedAt == nil && strings.TrimSpace(acct.Email) != ""
	}
	return false
}

// digestMailClaimTime is now at the store's precision, so a release finds
// the claim it made.
func digestMailClaimTime() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }

// digestMailKey is the provider idempotency key of one digest send.
func digestMailKey(kind string, parts ...string) string {
	digest := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return kind + ":" + hex.EncodeToString(digest[:])
}

// sendClaimedDigest sends one claimed digest and runs release when the send
// fails. The send outlives a cancelled sweep for at most the mail retry
// budget, like the other platform notices.
func (s *server) sendClaimedDigest(ctx context.Context, msg Message, release func(context.Context) error) error {
	timeout := time.Duration(api.MailRetryMaxWallClockMS) * time.Millisecond
	sendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	err := s.mailer.Send(sendCtx, msg)
	if err == nil {
		return nil
	}
	releaseCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer stop()
	return errors.Join(err, release(releaseCtx))
}

// mailSecretRotationDigest mails one recipient's weekly digest directly.
func (s *server) mailSecretRotationDigest(ctx context.Context, recipient string, notice secretrotation.DigestNotice) error {
	claims, ok := s.store.(state.SecretRotationDigestClaimStore)
	if !ok || s.mailer == nil {
		return nil
	}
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
	subject, body, ok := mail.SecretRotationDueBodyV1(acct.Email, notice.Digest)
	if !ok {
		return fmt.Errorf("secret rotation digest: render for %s failed", acct.ID)
	}
	claim := state.SecretRotationDigestClaim{OwnerAccountID: notice.OwnerAccountID, RecipientAccountID: acct.ID,
		WeekStart: notice.WeekStart, MailedAt: digestMailClaimTime()}
	claimed, err := claims.ClaimSecretRotationDigest(ctx, claim)
	if err != nil || !claimed {
		return err
	}
	week := notice.WeekStart.UTC().Format(time.DateOnly)
	return s.sendClaimedDigest(ctx, Message{To: []string{acct.Email}, Subject: subject, TextBody: body,
		MessageID: digestMailKey("secret_rotation_due", notice.OwnerAccountID, acct.ID, week)},
		func(ctx context.Context) error { return claims.ReleaseSecretRotationDigest(ctx, claim) })
}

// mailManagedPostgresAwake mails one database's weekly awake notice
// directly, while the managed_postgres_awake_email_enabled runtime flag is
// on.
func (s *server) mailManagedPostgresAwake(ctx context.Context, notice managedpostgres.AwakeNotice) error {
	claims := s.managedPostgresAwakeClaimer
	if claims == nil || s.mailer == nil || s.store == nil || !s.runtimeBool(runtimeConfigManagedPostgresAwakeEmail, false) {
		return nil
	}
	acct, err := s.store.AccountByID(ctx, notice.AccountID)
	if errors.Is(err, state.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if !digestMailAccountAvailable(acct) {
		return nil
	}
	subject, body, ok := mail.ManagedPostgresAwakeBodyV1(acct.Email, mail.ManagedPostgresAwakeNotice{DatabaseName: notice.DatabaseName,
		AwakeHoursPerDay: notice.AwakeHoursPerDay(), Starts: notice.Starts, Cause: notice.Cause, AppSlug: notice.AppSlug,
		Detail: notice.Detail, CauseStarts: notice.CauseStarts})
	if !ok {
		return fmt.Errorf("managed postgres awake notice: render for database %s failed", notice.DatabaseID)
	}
	at := digestMailClaimTime()
	claimed, err := claims.ClaimAwakeNoticeMail(ctx, notice.DatabaseID, notice.WeekStart, at)
	if err != nil || !claimed {
		return err
	}
	week := notice.WeekStart.UTC().Format(time.DateOnly)
	return s.sendClaimedDigest(ctx, Message{To: []string{acct.Email}, Subject: subject, TextBody: body,
		MessageID: digestMailKey("managed_postgres_awake", notice.DatabaseID, week)},
		func(ctx context.Context) error {
			return claims.ReleaseAwakeNoticeMail(ctx, notice.DatabaseID, notice.WeekStart, at)
		})
}
