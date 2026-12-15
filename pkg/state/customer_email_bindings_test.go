package state_test

import (
	"context"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261209094951 — keyless email bindings are per app and environment,
// idempotent to add, and production scopes share one binding.
func TestCustomerEmailBindings(t *testing.T) {
	t.Run("mem", func(t *testing.T) {
		checkCustomerEmailBindings(t, t.Context(), state.NewMemStore())
	})
	t.Run("pg", func(t *testing.T) {
		s, _, ctx := pgStoreWithPool(t)
		checkCustomerEmailBindings(t, ctx, s)
	})
}

func checkCustomerEmailBindings(t *testing.T, ctx context.Context, s interface {
	state.CustomerEmailBindingStore
	CreateAccount(ctx context.Context, email string, plan api.Plan) (state.Account, error)
	CreateApp(ctx context.Context, app state.App) (state.App, error)
}) {
	t.Helper()
	acct, err := s.CreateAccount(ctx, "email-bindings@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := s.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "email-bindings", Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 1, IdleTimeoutS: 60})
	if err != nil {
		t.Fatal(err)
	}
	production := state.CustomerEmailBindingEnvironment("default")
	if production != "production" || state.CustomerEmailBindingEnvironment("staging") != "staging" {
		t.Fatalf("environments: %q", production)
	}
	if bound, err := s.CustomerEmailBound(ctx, app.ID, production); err != nil || bound {
		t.Fatalf("bound before binding: %v %v", bound, err)
	}
	for i, want := range []bool{true, false} {
		if created, err := s.PutCustomerEmailBinding(ctx, app.ID, production); err != nil || created != want {
			t.Fatalf("put #%d: created=%v err=%v", i, created, err)
		}
	}
	if _, err := s.PutCustomerEmailBinding(ctx, app.ID, "staging"); err != nil {
		t.Fatal(err)
	}
	list, err := s.CustomerEmailBindings(ctx, app.ID)
	if err != nil || len(list) != 2 || list[0].Environment != "production" || list[1].Environment != "staging" || list[0].CreatedAt.IsZero() {
		t.Fatalf("list = %+v %v", list, err)
	}
	if bound, err := s.CustomerEmailBound(ctx, app.ID, "preview"); err != nil || bound {
		t.Fatalf("other environment bound: %v %v", bound, err)
	}
	if err := s.DeleteCustomerEmailBinding(ctx, app.ID, "staging"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteCustomerEmailBinding(ctx, app.ID, "staging"); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("delete twice: %v", err)
	}
	if bound, err := s.CustomerEmailBound(ctx, app.ID, production); err != nil || !bound {
		t.Fatalf("production binding lost: %v %v", bound, err)
	}
}
