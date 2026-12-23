package aidev

import (
	"crypto/sha256"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
)

// ADR-20261217191000. All apps and tokens share the pilot allowance.
func TestDevelopmentLimits(t *testing.T) {
	r := Issue{Name: "trial", IntegrationID: uuid.NewString(), Environment: "development", Models: []string{PilotModel}, Hours: 24, Budget: PilotBudget}
	if !r.Valid(true) {
		t.Fatal("valid pilot rejected")
	}
	for _, change := range []func(*Issue){
		func(x *Issue) { x.Hours++ }, func(x *Issue) { x.Environment = "production" }, func(x *Issue) { x.Models = []string{"*"} }, func(x *Issue) { x.Budget++ }, func(x *Issue) { x.Environment = "preview" },
	} {
		bad := r
		change(&bad)
		if bad.Valid(true) {
			t.Fatalf("invalid %+v", bad)
		}
	}
}

func TestDevelopmentLifecycle(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	store := New(pool)
	acct, app, integration := uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO accounts(id,email) VALUES($1,$2)`, acct, acct+"@example.invalid")
	exec(`INSERT INTO apps(id,account_id,slug,ram_mb) VALUES($1,$2,$3,256)`, app, acct, "dev-"+app[:8])
	exec(`INSERT INTO outbound_integrations(id,account_id,name,origin,token_hash,rate_per_second,burst,max_in_flight,request_timeout_ms,provider_auth_mode,allowed_methods,allowed_path_prefixes,credential_source,owner_kind,ai_provider)
 VALUES($1,$2,'dev-test','https://api.openai.com',decode(repeat('00',32),'hex'),1,2,2,30000,'managed','{POST}','{/v1/chat/completions}','customer_sealed','customer','openai')`, integration, acct)
	exec(`INSERT INTO outbound_app_bindings(account_id,app_id,integration_id) VALUES($1,$2,$3)`, acct, app, integration)
	exec(`INSERT INTO outbound_integration_credentials(integration_id,account_id,authorization_sealed) VALUES($1,$2,'test')`, integration, acct)
	r := Issue{Name: "dev", IntegrationID: integration, Environment: "development", Models: []string{PilotModel}, Hours: 1, Budget: PilotBudget}
	hash := sha256.Sum256([]byte("test"))
	token, err := store.Issue(ctx, acct, app, r, hash)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := store.Lookup(ctx, hash); err != nil || got.AppID != app || got.AccountID != acct || got.Plan != "free" {
		t.Fatalf("credential attribution %+v %v", got, err)
	}
	otherApp := uuid.NewString()
	exec(`INSERT INTO apps(id,account_id,slug,ram_mb) VALUES($1,$2,$3,256)`, otherApp, acct, "other-"+app[:8])
	if _, err := store.Issue(ctx, acct, otherApp, r, sha256.Sum256([]byte("unbound"))); !errors.Is(err, ErrDenied) {
		t.Fatalf("unbound app got access: %v", err)
	}
	if err := store.Revoke(ctx, acct, otherApp, token.ID); !errors.Is(err, ErrDenied) {
		t.Fatalf("cross-app revoke: %v", err)
	}

	if err = store.Reserve(ctx, token, uuid.NewString(), "another-model", 1); !errors.Is(err, ErrDenied) {
		t.Fatalf("model %v", err)
	}
	var n atomic.Int32
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			id := uuid.NewString()
			err := store.Reserve(ctx, token, id, PilotModel, 1000)
			if errors.Is(err, ErrBudget) {
				return
			}
			if err != nil {
				t.Error(err)
				return
			}
			n.Add(1)
			if err = store.Complete(ctx, id, 200, 1000, false); err != nil {
				t.Error(err)
			}
			if err = store.Complete(ctx, id, 500, 0, false); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	out, err := store.Overview(ctx, acct, app)
	if err != nil || n.Load() != PilotCalls || out.PilotCost != PilotBudget || out.FirstSuccess == nil || len(out.Calls) != 10 || len(out.Tokens) != 1 || out.Tokens[0].Used != PilotBudget {
		t.Fatalf("usage %+v err %v", out, err)
	}
	if isolated, err := store.Overview(ctx, acct, otherApp); err != nil || len(isolated.Calls) > 0 || len(isolated.Tokens) > 0 || isolated.PilotCalls != PilotCalls {
		t.Fatalf("app isolation %+v %v", isolated, err)
	}
	exec(`INSERT INTO outbound_app_bindings(account_id,app_id,integration_id) VALUES($1,$2,$3)`, acct, otherApp, integration)
	extra, err := store.Issue(ctx, acct, otherApp, r, sha256.Sum256([]byte("other-app")))
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Reserve(ctx, extra, uuid.NewString(), PilotModel, 1); !errors.Is(err, ErrBudget) {
		t.Fatalf("app reset pilot: %v", err)
	}
	if err = store.Revoke(ctx, acct, app, token.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = store.Lookup(ctx, hash); !errors.Is(err, ErrDenied) {
		t.Fatal("revoked")
	}
	second, err := store.Issue(ctx, acct, app, r, sha256.Sum256([]byte("again")))
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Reserve(ctx, second, uuid.NewString(), PilotModel, 1); !errors.Is(err, ErrBudget) {
		t.Fatalf("rotation reset %v", err)
	}
	exec(`UPDATE accounts SET plan='pro' WHERE id=$1`, acct)
	exec(`UPDATE apps SET preview_of_slug='base',preview_pr_state='open',preview_pr_number=123,preview_expires_at=now()+interval '10 minutes' WHERE id=$1`, app)
	r.Environment = "preview"
	r.PreviewApproved = true
	h := sha256.Sum256([]byte("preview"))
	preview, err := store.Issue(ctx, acct, app, r, h)
	if err != nil {
		t.Fatal(err)
	}
	if time.Until(preview.Expires) > 11*time.Minute {
		t.Fatal("preview token outlives preview")
	}
	if _, err := store.Lookup(ctx, sha256.Sum256([]byte("again"))); !errors.Is(err, ErrDenied) {
		t.Fatalf("wrong environment: %v", err)
	}
	if err = store.Reserve(ctx, preview, uuid.NewString(), PilotModel, PilotBudget); err != nil {
		t.Fatal(err)
	}
	other, err := store.Issue(ctx, acct, app, r, sha256.Sum256([]byte("pr2")))
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Reserve(ctx, other, uuid.NewString(), PilotModel, 1); !errors.Is(err, ErrBudget) {
		t.Fatalf("shared preview budget %v", err)
	}
	exec(`UPDATE apps SET preview_pr_state='closed' WHERE id=$1`, app)
	if _, err = store.Lookup(ctx, h); !errors.Is(err, ErrDenied) {
		t.Fatal("closed preview")
	}
	if err = store.Reserve(ctx, preview, uuid.NewString(), PilotModel, 1); !errors.Is(err, ErrDenied) {
		t.Fatalf("closed preview admitted stale credential: %v", err)
	}
	exec(`UPDATE apps SET preview_pr_state='open' WHERE id=$1`, app)
	if _, err = store.Lookup(ctx, h); !errors.Is(err, ErrDenied) {
		t.Fatal("reopened preview resurrected token")
	}
	v := Suite{Name: "test", Version: 1, Digest: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}
	if !errors.Is(store.Review(ctx, acct, app, v, false), ErrDenied) {
		t.Fatal("unapproved")
	}
	if err = store.Review(ctx, acct, app, v, true); err != nil {
		t.Fatal(err)
	}
	if err = store.Review(ctx, acct, app, v, false); err != nil {
		t.Fatal(err)
	}
	v.Digest = "b" + v.Digest[1:]
	if !errors.Is(store.Review(ctx, acct, app, v, true), ErrConflict) {
		t.Fatal("overwrote approval")
	}
}
