package state_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type apiConsumerQuotaStore = contractTestStore

// TestAPIConsumerQuota pins the lifetime consumer cap (ADR-20261210122852
// amendment 3) on both stores: revoked consumers still count.
func TestAPIConsumerQuota(t *testing.T) {
	for _, tc := range []struct {
		name  string
		store func(t *testing.T) (apiConsumerQuotaStore, context.Context)
	}{
		{name: "mem", store: func(t *testing.T) (apiConsumerQuotaStore, context.Context) { return state.NewMemStore(), t.Context() }},
		{name: "pg", store: func(t *testing.T) (apiConsumerQuotaStore, context.Context) { return pgStore(t) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, ctx := tc.store(t)
			acct, err := store.CreateAccount(ctx, "consumer-quota-"+uuid.NewString()+"@example.com", api.PlanFree)
			if err != nil {
				t.Fatal(err)
			}
			app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "cq-" + uuid.NewString()[:8],
				Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 1})
			if err != nil {
				t.Fatal(err)
			}
			const limit = 2
			first, err := store.CreateAPIConsumerUnderQuota(ctx, acct.ID, app.ID, "", "c1", "C1", limit)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.CreateAPIConsumerUnderQuota(ctx, acct.ID, app.ID, "", "c1", "C1", limit); !errors.Is(err, state.ErrConflict) {
				t.Fatalf("duplicate external_ref: %v, want ErrConflict", err)
			}
			if _, err := store.RevokeAPIConsumer(ctx, acct.ID, first.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := store.CreateAPIConsumerUnderQuota(ctx, acct.ID, app.ID, "", "c2", "C2", limit); err != nil {
				t.Fatal(err)
			}
			_, err = store.CreateAPIConsumerUnderQuota(ctx, acct.ID, app.ID, "", "c3", "C3", limit)
			var quota *state.APIConsumerQuotaError
			if !errors.As(err, &quota) || quota.Limit != limit || quota.Observed != limit {
				t.Fatalf("over the cap: %v, want quota error %d/%d", err, limit, limit)
			}
			if got := fmt.Sprint(quota); got == "" {
				t.Fatal("empty quota error")
			}
		})
	}
}
