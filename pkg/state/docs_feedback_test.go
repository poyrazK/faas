package state_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261223190000 — reports are limited per account, listed newest first,
// and deleted past retention or with the account.
func exerciseDocsFeedback(t *testing.T, store contractTestStore) {
	t.Helper()
	ctx := context.Background()
	acct, err := store.CreateAccount(ctx, "docs-feedback-"+time.Now().Format("150405.000000")+"@example.com", api.PlanFree)
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	since := now.Add(-24 * time.Hour)
	record := func(page string, at time.Time) (string, int) {
		t.Helper()
		id, used, err := store.RecordDocsFeedback(ctx, state.DocsFeedback{AccountID: acct.ID, Page: page, Section: "limits", Message: "The limit is wrong.", CreatedAt: at}, since, 2)
		if err != nil {
			t.Fatalf("RecordDocsFeedback: %v", err)
		}
		return id, used
	}
	record("cron", now.Add(-48*time.Hour)) // outside the window: does not count
	if id, used := record("cron", now.Add(-time.Hour)); id == "" || used != 1 {
		t.Fatalf("first report = %q, used %d", id, used)
	}
	last, used := record("rollouts", now)
	if last == "" || used != 2 {
		t.Fatalf("second report = %q, used %d", last, used)
	}
	if id, used := record("cron", now); id != "" || used != 2 {
		t.Fatalf("report over the limit = %q, used %d; want refused at 2", id, used)
	}
	if _, _, err := store.RecordDocsFeedback(ctx, state.DocsFeedback{AccountID: acct.ID, Page: "cron", CreatedAt: now}, since, 2); !errors.Is(err, state.ErrInvalidArgument) {
		t.Fatalf("empty message = %v, want ErrInvalidArgument", err)
	}

	rows, err := store.ListDocsFeedback(ctx, since, "", 10)
	if err != nil || len(rows) != 2 || rows[0].ID != last || rows[0].Page != "rollouts" || rows[0].Section != "limits" ||
		rows[0].Message != "The limit is wrong." || rows[0].AccountID != acct.ID || !rows[0].CreatedAt.Equal(now) {
		t.Fatalf("list = %+v, %v; want the two recent reports, newest first", rows, err)
	}
	if rows, err := store.ListDocsFeedback(ctx, since, "cron", 10); err != nil || len(rows) != 1 || rows[0].Page != "cron" {
		t.Fatalf("list cron = %+v, %v", rows, err)
	}
	if n, err := store.DeleteDocsFeedbackBefore(ctx, since, 10); err != nil || n != 1 {
		t.Fatalf("delete old = %d, %v; want 1", n, err)
	}
	if err := store.MarkAccountDeletionPending(ctx, acct.ID); err != nil {
		t.Fatalf("MarkAccountDeletionPending: %v", err)
	}
	if err := store.DeleteAccount(ctx, acct.ID); err != nil {
		t.Fatalf("DeleteAccount: %v", err)
	}
	if rows, err := store.ListDocsFeedback(ctx, since, "", 10); err != nil || len(rows) != 0 {
		t.Fatalf("after account deletion = %+v, %v; want none", rows, err)
	}
}

func TestMemStoreDocsFeedback(t *testing.T) {
	exerciseDocsFeedback(t, state.NewMemStore())
}

func TestPgStoreDocsFeedback(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(context.Background(), pool); err != nil {
		t.Fatalf("db.MigrateUp: %v", err)
	}
	exerciseDocsFeedback(t, state.NewPgStore(pool))
}
