package apidserver_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

// noticeLinks records every link a direct send made.
type noticeLinks struct {
	mu    sync.Mutex
	links []string
	ids   []string
	at    []time.Time
}

func (l *noticeLinks) add(kind, id string, at time.Time) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.links, l.ids, l.at = append(l.links, kind), append(l.ids, id), append(l.at, at)
	return true, nil
}

func (l *noticeLinks) LinkCapEventMail(_ context.Context, event managedpostgres.CapEvent, id string) (bool, error) {
	return l.add("cap:"+event.Threshold, id, time.Time{})
}

func (l *noticeLinks) LinkRestoreSlotNoticeMail(_ context.Context, _, kind, id string) (bool, error) {
	return l.add("restore_slot:"+kind, id, time.Time{})
}

func (l *noticeLinks) LinkPlanExcessNoticeMail(_ context.Context, _ string, deleteAt time.Time, id string) (bool, error) {
	return l.add("plan_excess", id, deleteAt)
}

func (l *noticeLinks) LinkPlanExcessReminderMail(_ context.Context, _ string, deleteAt time.Time, id string) (bool, error) {
	return l.add("plan_excess_reminder", id, deleteAt)
}

// noticeServer is the server's managed Postgres notify hooks.
type noticeServer interface {
	NoticeManagedPostgresCap(context.Context, managedpostgres.CapEvent) error
	NoticeManagedPostgresRestoreSlot(context.Context, managedpostgres.RestoreSlotNotice) error
	NoticeManagedPostgresPlanExcess(context.Context, managedpostgres.PlanExcessNotice) error
}

// With the outbox off (production), the managed Postgres cap, restore slot
// and plan excess emails go through the platform mailer while
// managed_postgres_notice_email_enabled is on, and each is linked only after
// the provider accepted it (ADR-20261025094915 amendment 2026-12-15).
func TestManagedPostgresNoticesMailThroughPlatformMailer(t *testing.T) {
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Second)
	deleteAt := now.AddDate(0, 0, 30)
	setup := func(t *testing.T) (*state.MemStore, state.Account, *noticeLinks) {
		t.Helper()
		store := state.NewMemStore()
		acct, err := store.CreateAccount(ctx, "dbowner@example.com", api.PlanPro)
		if err != nil {
			t.Fatal(err)
		}
		return store, acct, &noticeLinks{}
	}
	notices := func(acct state.Account) []func(context.Context, noticeServer) error {
		dbID := "5d1c0f3e-7a43-4a55-8a0e-2f7d1c3b9a10"
		return []func(context.Context, noticeServer) error{
			func(ctx context.Context, s noticeServer) error {
				return s.NoticeManagedPostgresCap(ctx, managedpostgres.CapEvent{SubjectID: acct.ID, PeriodStart: time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC),
					Threshold: managedpostgres.CapThresholdWarning, ReachedAt: now, Used: 80 * 3600, Allowance: 100 * 3600, Ceiling: 100 * 3600})
			},
			func(ctx context.Context, s noticeServer) error {
				return s.NoticeManagedPostgresRestoreSlot(ctx, managedpostgres.RestoreSlotNotice{AccountID: acct.ID, DatabaseID: dbID,
					DatabaseName: "orders-restore", Kind: managedpostgres.RestoreSlotNoticeEnding, SlotUntil: now.Add(48 * time.Hour), RecordedAt: now})
			},
			func(ctx context.Context, s noticeServer) error {
				return s.NoticeManagedPostgresPlanExcess(ctx, managedpostgres.PlanExcessNotice{AccountID: acct.ID, DatabaseID: dbID,
					DatabaseName: "orders", ServiceClass: managedpostgres.ClassDevelopment, Reason: managedpostgres.PlanExcessDatabaseLimit,
					RecordedAt: now, DeleteAt: deleteAt})
			},
		}
	}

	t.Run("flag off sends and links nothing", func(t *testing.T) {
		store, acct, links := setup(t)
		srv, mailer := apidserver.ManagedPostgresNoticeMailHarness(t, store, links, false)
		for _, notify := range notices(acct) {
			if err := notify(ctx, srv); err != nil {
				t.Fatal(err)
			}
		}
		if len(mailer.Snapshot()) != 0 || len(links.links) != 0 {
			t.Fatalf("sends %d, links %v", len(mailer.Snapshot()), links.links)
		}
	})

	t.Run("flag on sends then links each notice", func(t *testing.T) {
		store, acct, links := setup(t)
		srv, mailer := apidserver.ManagedPostgresNoticeMailHarness(t, store, links, true)
		for _, notify := range notices(acct) {
			if err := notify(ctx, srv); err != nil {
				t.Fatal(err)
			}
		}
		sends := mailer.Snapshot()
		if len(sends) != 3 || strings.Join(links.links, ",") != "cap:warning,restore_slot:ending,plan_excess" {
			t.Fatalf("sends %d, links %v", len(sends), links.links)
		}
		for i, prefix := range []string{"managed_postgres_cap:", "managed_postgres_restore_slot:", "managed_postgres_plan_excess:"} {
			if len(sends[i].To) != 1 || sends[i].To[0] != "dbowner@example.com" || !strings.HasPrefix(sends[i].MessageID, prefix) {
				t.Fatalf("send %d = %+v", i, sends[i])
			}
		}
		// The plan excess email names the deletion date, and the link
		// records that same date: deletion only on a mailed date.
		if !strings.Contains(sends[2].TextBody, deleteAt.Format("2006-01-02")) || !links.at[2].Equal(deleteAt) {
			t.Fatalf("plan excess body/link date mismatch: link %v, body %q", links.at[2], sends[2].TextBody)
		}
	})

	t.Run("failed send is not linked and retries under the same key", func(t *testing.T) {
		store, acct, links := setup(t)
		srv, mailer := apidserver.ManagedPostgresNoticeMailHarness(t, store, links, true)
		plan := notices(acct)[2]
		mailer.SetSendErr(errors.New("provider down"))
		if err := plan(ctx, srv); err == nil {
			t.Fatal("failed send reported success")
		}
		if len(links.links) != 0 {
			t.Fatalf("a failed send was linked: %v", links.links)
		}
		mailer.SetSendErr(nil)
		if err := plan(ctx, srv); err != nil {
			t.Fatal(err)
		}
		sends := mailer.Snapshot()
		if len(sends) != 2 || sends[0].MessageID != sends[1].MessageID || len(links.links) != 1 {
			t.Fatalf("retry: %d sends, keys %q / %q, links %v", len(sends), sends[0].MessageID, sends[len(sends)-1].MessageID, links.links)
		}
	})

	t.Run("deleting account is not mailed", func(t *testing.T) {
		store, acct, links := setup(t)
		if err := store.UpdateAccountStatus(ctx, acct.ID, state.AccountDeletedPending); err != nil {
			t.Fatal(err)
		}
		srv, mailer := apidserver.ManagedPostgresNoticeMailHarness(t, store, links, true)
		for _, notify := range notices(acct) {
			if err := notify(ctx, srv); err != nil {
				t.Fatal(err)
			}
		}
		if len(mailer.Snapshot()) != 0 || len(links.links) != 0 {
			t.Fatalf("sends %d, links %v", len(mailer.Snapshot()), links.links)
		}
	})
}
