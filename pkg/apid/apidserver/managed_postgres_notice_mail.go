package apidserver

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mail"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

// Managed Postgres notices sent through the platform mailer
// (ADR-20261025094915 amendment 2026-12-15).
//
// The compute cap and egress hold, restore slot and plan excess emails were
// built on the internal mail outbox, which only maild delivers; production
// sends Gregale's mail through the platform mailer and runs no maild, so
// those emails were never sent. With the outbox off and the
// managed_postgres_notice_email_enabled runtime flag on, apid sends each
// notice directly and then links it in its row. Send first, link after: a
// notice is never marked mailed without an email, which matters most for
// plan excess, whose database is deleted only on a date an email named. A
// failure between the two re-sends on the next sweep under the same
// provider idempotency key, so the provider drops the duplicate.

// noticeMailID is the id one notice's send is linked under, derived from
// the same parts as its provider idempotency key so a retry reuses both.
func noticeMailID(kind string, parts ...string) (id, key string) {
	key = digestMailKey(kind, parts...)
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte(key)).String(), key
}

// managedPostgresNoticeMailOn reports whether a direct send may run.
func (s *server) managedPostgresNoticeMailOn() bool {
	return s.managedPostgresNoticeLinker != nil && s.mailer != nil && s.store != nil &&
		s.runtimeBool(runtimeConfigManagedPostgresNoticeEmail, false)
}

// managedPostgresNoticeRecipient is the account a notice goes to, or ok
// false when there is nobody to mail (an organization subject, a gone,
// inactive or deleting account), as the outbox decides.
func (s *server) managedPostgresNoticeRecipient(ctx context.Context, accountID string) (state.Account, bool, error) {
	acct, err := s.store.AccountByID(ctx, accountID)
	if errors.Is(err, state.ErrNotFound) {
		return state.Account{}, false, nil
	}
	if err != nil {
		return state.Account{}, false, err
	}
	return acct, digestMailAccountAvailable(acct), nil
}

// sendThenLink sends msg and, once the provider accepted it, runs link.
func (s *server) sendThenLink(ctx context.Context, msg Message, link func(context.Context) (bool, error)) error {
	timeout := time.Duration(api.MailRetryMaxWallClockMS) * time.Millisecond
	sendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	if err := s.mailer.Send(sendCtx, msg); err != nil {
		return err
	}
	linkCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer stop()
	_, err := link(linkCtx) // false: another apid linked it first
	return err
}

// mailManagedPostgresCap mails one compute threshold or egress hold.
func (s *server) mailManagedPostgresCap(ctx context.Context, event managedpostgres.CapEvent) error {
	if !s.managedPostgresNoticeMailOn() || event.Mailed {
		return nil
	}
	acct, ok, err := s.managedPostgresNoticeRecipient(ctx, event.SubjectID)
	if err != nil || !ok {
		return err
	}
	subject, body, ok := mail.ManagedPostgresCapBodyV1(acct.Email, mail.ManagedPostgresCapNotice{DatabaseName: event.DatabaseName,
		Threshold: event.Threshold, UsedSeconds: event.Used, Allowance: event.Allowance, Ceiling: event.Ceiling, Overage: event.Overage,
		ReachedAt: event.ReachedAt})
	if !ok {
		return nil // a threshold with no email of its own
	}
	period := event.PeriodStart.UTC().Format(time.DateOnly)
	mailID, key := noticeMailID("managed_postgres_cap", event.SubjectID, event.DatabaseID, period, event.Threshold)
	return s.sendThenLink(ctx, Message{To: []string{acct.Email}, Subject: subject, TextBody: body, MessageID: key},
		func(ctx context.Context) (bool, error) {
			return s.managedPostgresNoticeLinker.LinkCapEventMail(ctx, event, mailID)
		})
}

// mailManagedPostgresRestoreSlot mails one restore slot notice.
func (s *server) mailManagedPostgresRestoreSlot(ctx context.Context, notice managedpostgres.RestoreSlotNotice) error {
	if !s.managedPostgresNoticeMailOn() {
		return nil
	}
	acct, ok, err := s.managedPostgresNoticeRecipient(ctx, notice.AccountID)
	if err != nil || !ok {
		return err
	}
	subject, body, ok := mail.ManagedPostgresRestoreSlotBodyV1(acct.Email, mail.ManagedPostgresRestoreSlotNotice{Kind: notice.Kind,
		DatabaseName: notice.DatabaseName, SlotUntil: notice.SlotUntil, RestorableUntil: notice.RestorableUntil})
	if !ok {
		return fmt.Errorf("managed postgres restore slot notice: render for database %s failed", notice.DatabaseID)
	}
	mailID, key := noticeMailID("managed_postgres_restore_slot", notice.DatabaseID, notice.Kind,
		notice.RecordedAt.UTC().Format(time.RFC3339Nano))
	return s.sendThenLink(ctx, Message{To: []string{acct.Email}, Subject: subject, TextBody: body, MessageID: key},
		func(ctx context.Context) (bool, error) {
			return s.managedPostgresNoticeLinker.LinkRestoreSlotNoticeMail(ctx, notice.DatabaseID, notice.Kind, mailID)
		})
}

// mailManagedPostgresPlanExcess mails one plan excess notice or its
// reminder. The link records the deletion date the sent email named.
func (s *server) mailManagedPostgresPlanExcess(ctx context.Context, notice managedpostgres.PlanExcessNotice) error {
	if !s.managedPostgresNoticeMailOn() || notice.Reminder && notice.DeleteAt.IsZero() {
		return nil
	}
	acct, ok, err := s.managedPostgresNoticeRecipient(ctx, notice.AccountID)
	if err != nil || !ok {
		return err
	}
	subject, body, ok := mail.ManagedPostgresPlanExcessBodyV1(acct.Email, mail.ManagedPostgresPlanExcessNotice{Reason: notice.Reason,
		DatabaseName: notice.DatabaseName, ServiceClass: string(notice.ServiceClass), DeleteAt: notice.DeleteAt, Reminder: notice.Reminder})
	if !ok {
		return fmt.Errorf("managed postgres plan excess notice: render for database %s failed", notice.DatabaseID)
	}
	kind := "managed_postgres_plan_excess"
	if notice.Reminder {
		kind = "managed_postgres_plan_excess_reminder"
	}
	var deleteAt string
	if !notice.DeleteAt.IsZero() {
		deleteAt = notice.DeleteAt.UTC().Format(time.RFC3339Nano)
	}
	mailID, key := noticeMailID(kind, notice.DatabaseID, notice.RecordedAt.UTC().Format(time.RFC3339Nano), deleteAt)
	return s.sendThenLink(ctx, Message{To: []string{acct.Email}, Subject: subject, TextBody: body, MessageID: key},
		func(ctx context.Context) (bool, error) {
			if notice.Reminder {
				return s.managedPostgresNoticeLinker.LinkPlanExcessReminderMail(ctx, notice.DatabaseID, notice.DeleteAt, mailID)
			}
			return s.managedPostgresNoticeLinker.LinkPlanExcessNoticeMail(ctx, notice.DatabaseID, notice.DeleteAt, mailID)
		})
}
