//go:build !no_pg

package state_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type wakeLifecycleTrace struct{ reads atomic.Int32 }

func (tr *wakeLifecycleTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	tr.reads.Add(1)
	return ctx
}
func (*wakeLifecycleTrace) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// Compare each fresh read with the full policy used before consolidation.
// Include the legacy company hold, which can override an active creator.
func TestPgAppWakeLifecycle(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	user, err := store.CreateAccountWithPersonalOrg(ctx, state.CreateAccountWithPersonalOrgParams{
		Email: "wake-lifecycle@example.com", Plan: api.PlanPro,
	})
	if err != nil {
		t.Fatal(err)
	}
	org, err := store.CreateOrg(ctx, state.Org{Slug: "wake-company", Name: "Wake Company", Plan: api.PlanPro})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddOrgMember(ctx, org.ID, user.Account.ID, state.OrgRoleDeveloper, nil); err != nil {
		t.Fatal(err)
	}
	create := func(slug, orgID string) string {
		t.Helper()
		app, err := store.CreateApp(ctx, state.App{Slug: slug, AccountID: user.Account.ID, OrgID: orgID,
			Type: state.AppTypeApp, Status: state.AppActive, RAMMB: 256, MaxConcurrency: 1, IdleTimeoutS: 60})
		if err != nil {
			t.Fatal(err)
		}
		return app.ID
	}
	personal := create("wake-personal", user.PersonalOrg.ID)
	company := create("wake-company-app", org.ID)
	trace := &wakeLifecycleTrace{}
	cfg := pool.Config()
	cfg.ConnConfig.Tracer = trace
	traced, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer traced.Close()
	reader := state.NewPgStore(traced)
	check := func(name, id string, wantCode string) {
		t.Helper()
		app, err := store.AppByID(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		owner, err := state.AppResourceAccount(ctx, store, app)
		if err != nil {
			t.Fatal(err)
		}
		trace.reads.Store(0)
		got, err := state.ReadAppWakeLifecycle(ctx, reader, id)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if n := trace.reads.Load(); n != 1 {
			t.Fatalf("%s: got %d queries, want 1", name, n)
		}
		var gotCode, policyCode string
		if got.InactiveOwner != nil {
			gotCode = got.InactiveOwner.Code
		}
		if !owner.Active() {
			policyCode = owner.InactiveProblem().Code
		}
		if got.Status != app.Status || gotCode != policyCode || gotCode != wantCode {
			t.Fatalf("%s: got %s/%q, full policy %s/%q, want %q", name, got.Status, gotCode, app.Status, policyCode, wantCode)
		}
	}
	check("personal", personal, "")
	if _, changed, err := store.BeginAppParkTransition(ctx, personal, state.AppActive); err != nil || !changed {
		t.Fatalf("park: changed=%v err=%v", changed, err)
	}
	check("park after admission", personal, "")
	if err := store.UpdateAccountStatus(ctx, user.Account.ID, state.AccountPastDue); err != nil {
		t.Fatal(err)
	}
	check("past due keeps serving", personal, "")
	if err := store.UpdateAccountStatus(ctx, user.Account.ID, state.AccountSuspended); err != nil {
		t.Fatal(err)
	}
	check("suspended personal", personal, api.CodeBillingPastDue)
	check("legacy company creator suspended", company, api.CodeBillingPastDue)
	if err := store.UpdateAccountStatus(ctx, user.Account.ID, state.AccountActive); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetAccountAbuseHold(ctx, org.ID, state.AccountAbuseHoldOperator, user.Account.CreatedAt); err != nil {
		t.Fatal(err)
	}
	check("legacy company hold", company, api.CodeAccountAbuseHold)
	// The database enables shared ownership on the free plan. Direct
	// writes to the flag are overwritten by the ownership trigger.
	if err := store.UpdateOrgPlan(ctx, org.ID, api.PlanFree); err != nil {
		t.Fatal(err)
	}
	if current, err := store.OrgByID(ctx, org.ID); err != nil || !current.ResourceOwnershipEnabled {
		t.Fatalf("expected shared ownership after plan change, err=%v", err)
	}
	check("shared owner hold", company, api.CodeAccountAbuseHold)
	if _, err := store.ReleaseAccountAbuseHold(ctx, org.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetAccountAbuseHold(ctx, user.Account.ID, state.AccountAbuseHoldOperator, user.Account.CreatedAt); err != nil {
		t.Fatal(err)
	}
	check("personal hold", personal, api.CodeAccountAbuseHold)
	check("shared owner ignores creator hold", company, "")
	if err := store.UpdateOrgStatus(ctx, org.ID, state.OrgStatusSuspended); err != nil {
		t.Fatal(err)
	}
	check("shared owner suspended", company, api.CodeBillingPastDue)
	if _, err := state.ReadAppWakeLifecycle(ctx, reader, uuid.NewString()); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("missing app: %v", err)
	}
}
