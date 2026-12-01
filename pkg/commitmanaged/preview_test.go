package commitmanaged

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	commitwork "github.com/onebox-faas/faas/pkg/commit"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

type publicationDuringPoll struct {
	Store
	pg     *state.PgStore
	before func()
}

func (s publicationDuringPoll) AcceptCommitPublication(ctx context.Context, account, source string, event commitwork.Event) (state.CommitReceipt, error) {
	s.before()
	return s.pg.AcceptCommitPublication(ctx, account, source, event)
}

func TestCommitRelayHoldsPublicationDuringPauseAndRevocation(t *testing.T) {
	t.Setenv(pgtest.UseTemplateDatabase, "1")
	ctx := t.Context()
	e := newChangesEnv(t, true)
	if _, err := e.store.SetCommitSourceEnabled(ctx, e.account.ID, e.source.ID, false); err != nil {
		t.Fatal(err)
	}
	source, err := e.store.CreateCommitSource(ctx, state.CommitSource{
		AccountID: e.account.ID, AppID: e.app.ID, Name: "orders", Destination: "event", ContractVersion: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := commitwork.SealConnection(e.manager.Identities[0].Recipient(), source.ID, "postgres://relay:fixture@db.example.com/shop?sslmode=verify-full")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.store.SetCommitSourceConnection(ctx, e.account.ID, source.ID, sealed); err != nil {
		t.Fatal(err)
	}
	customer := pgtest.OpenDatabase(t)
	if _, err := customer.Exec(ctx, commitwork.Schema); err != nil {
		t.Fatal(err)
	}
	if _, err := customer.Exec(ctx, "INSERT INTO public.gregale_commit_binding(source_id) VALUES ($1::uuid)", source.ID); err != nil {
		t.Fatal(err)
	}
	eventID := uuid.NewString()
	if _, err := customer.Exec(ctx, "INSERT INTO public.gregale_outbox(event_id,event_type,payload) VALUES ($1::uuid,'order.created','{}')", eventID); err != nil {
		t.Fatal(err)
	}
	opens := 0
	e.manager.Open = func(ctx context.Context, _ string, _ commitwork.NetworkPolicy) (*pgxpool.Pool, error) {
		opens++
		return pgxpool.NewWithConfig(ctx, customer.Config().Copy())
	}
	allowed := true
	e.manager.CapabilityEnabled = func(capability string, subject platformflags.Subject) bool {
		return capability == "gregale-commit" && subject.AccountID == e.account.ID &&
			subject.Plan == string(e.account.Plan) && allowed
	}
	makeDue := func(t *testing.T) {
		t.Helper()
		if _, err := e.control.Exec(ctx, `UPDATE commit_sources
           SET relay_next_poll_at='-infinity', last_checked_at=NULL WHERE id=$1::uuid`, source.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := customer.Exec(ctx, "UPDATE public.gregale_outbox SET next_attempt_at='-infinity'"); err != nil {
			t.Fatal(err)
		}
	}
	assertPending := func(t *testing.T) {
		t.Helper()
		var pending bool
		if err := customer.QueryRow(ctx, "SELECT accepted_at IS NULL AND blocked_code IS NULL FROM public.gregale_outbox WHERE event_id=$1::uuid", eventID).Scan(&pending); err != nil || !pending {
			t.Fatalf("expected retryable event, pending=%t err=%v", pending, err)
		}
	}
	t.Run("a stale poll cannot admit after pause and resume", func(t *testing.T) {
		var transitionErr error
		e.manager.Store = publicationDuringPoll{Store: e.store, pg: e.store, before: func() {
			if _, transitionErr = e.store.SetCommitSourceEnabled(ctx, e.account.ID, source.ID, false); transitionErr == nil {
				_, transitionErr = e.store.SetCommitSourceEnabled(ctx, e.account.ID, source.ID, true)
			}
		}}
		if err := e.manager.Tick(ctx); err != nil || transitionErr != nil {
			t.Fatalf("poll=%v pause/resume=%v", err, transitionErr)
		}
		assertPending(t)
	})
	t.Run("revocation stops an in-flight poll and new connections", func(t *testing.T) {
		makeDue(t)
		e.manager.Store = publicationDuringPoll{Store: e.store, pg: e.store, before: func() { allowed = false }}
		if err := e.manager.Tick(ctx); err != nil {
			t.Fatal(err)
		}
		assertPending(t)
		makeDue(t)
		before := opens
		if err := e.manager.Tick(ctx); err != nil || opens != before {
			t.Fatalf("revoked source opened a customer connection, before=%d after=%d err=%v", before, opens, err)
		}
		assertPending(t)
	})
	t.Run("account suspension during admission holds the event", func(t *testing.T) {
		allowed = true
		makeDue(t)
		var transitionErr error
		e.manager.Store = publicationDuringPoll{Store: e.store, pg: e.store, before: func() {
			transitionErr = e.store.UpdateAccountStatus(ctx, e.account.ID, state.AccountSuspended)
		}}
		if err := e.manager.Tick(ctx); err != nil || transitionErr != nil {
			t.Fatalf("poll=%v suspension=%v", err, transitionErr)
		}
		assertPending(t)
		if err := e.store.UpdateAccountStatus(ctx, e.account.ID, state.AccountActive); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("restoring access delivers the held event", func(t *testing.T) {
		allowed = true
		e.manager.Store = e.store
		makeDue(t)
		if err := e.manager.Tick(ctx); err != nil {
			t.Fatal(err)
		}
		receipt, err := e.store.CommitReceiptByEvent(ctx, e.account.ID, source.ID, eventID)
		if err != nil || receipt.Publication == nil {
			t.Fatalf("held event did not publish: receipt=%+v err=%v", receipt, err)
		}
	})
	t.Run("receipt capacity reports a bounded retry and recovers", func(t *testing.T) {
		if _, err := e.control.Exec(ctx, `INSERT INTO commit_receipts(id,account_id,source_id,event_id,event_type,payload,invocation_id)
 SELECT gen_random_uuid(),$1::uuid,$2::uuid,gen_random_uuid(),'order.created','{}',gen_random_uuid()
 FROM generate_series(1,9999)`, e.account.ID, source.ID); err != nil {
			t.Fatal(err)
		}
		next := uuid.NewString()
		if _, err := customer.Exec(ctx, "INSERT INTO public.gregale_outbox(event_id,event_type,payload) VALUES ($1::uuid,'order.created','{}')", next); err != nil {
			t.Fatal(err)
		}
		makeDue(t)
		if err := e.manager.Tick(ctx); err != nil {
			t.Fatal(err)
		}
		observed, err := e.store.CommitSourceByID(ctx, e.account.ID, source.ID)
		if err != nil || observed.RelayStatus != "receipt_capacity" || observed.PendingEvents == nil || *observed.PendingEvents != 1 {
			t.Fatalf("missing actionable capacity status: %+v (%v)", observed, err)
		}
		var backoffMS int
		if err := e.control.QueryRow(ctx, `SELECT relay_poll_backoff_ms FROM commit_sources WHERE id=$1::uuid`, source.ID).Scan(&backoffMS); err != nil || backoffMS != int(relayMinBackoff.Milliseconds()) {
			t.Fatalf("capacity backoff=%dms (%v)", backoffMS, err)
		}
		if _, err := e.store.CommitReceiptByEvent(ctx, e.account.ID, source.ID, next); !errors.Is(err, state.ErrNotFound) {
			t.Fatalf("event received a receipt at capacity: %v", err)
		}
		if _, err := e.control.Exec(ctx, `INSERT INTO commit_receipt_limit_overrides(account_id,receipt_limit) VALUES($1::uuid,10001)`, e.account.ID); err != nil {
			t.Fatal(err)
		}
		makeDue(t)
		if err := e.manager.Tick(ctx); err != nil {
			t.Fatal(err)
		}
		if receipt, err := e.store.CommitReceiptByEvent(ctx, e.account.ID, source.ID, next); err != nil || receipt.Publication == nil {
			t.Fatalf("pending event did not publish after increasing capacity: %+v (%v)", receipt, err)
		}
		observed, err = e.store.CommitSourceByID(ctx, e.account.ID, source.ID)
		if err != nil || observed.RelayStatus != "healthy" {
			t.Fatalf("capacity status did not clear: %+v (%v)", observed, err)
		}
	})
}
