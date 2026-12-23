package state

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261215162338
func TestProductFeeCreditsMemory(t *testing.T) {
	s := NewMemStore()
	productFeeCreditsContract(t, s, s.SeedProductPlanHistoryForTest)
}

// adr: 20261215162338
func TestProductFeeCreditsPostgres(t *testing.T) {
	s := newPgStore(t)
	productFeeCreditsContract(t, s, func(account, app, tenant, revision, plan string, first bool, at time.Time) {
		if _, err := s.pool.Exec(t.Context(), `INSERT INTO product_control_plan_history(account_id,app_id,tenant_id,revision,plan,first_assignment,effective_at)
VALUES ($1,$2,$3,$4,$5,$6,$7)`, account, app, tenant, revision, plan, first, at); err != nil {
			t.Fatal(err)
		}
	})
}

// productFeeCreditsContract: a credit note can credit a finalized month's
// plan fee by any amount; the fee credits of a statement add up to at most
// its fees, including concurrent ones (ADR-20261215162338 amendment 1).
func productFeeCreditsContract(t *testing.T, s productBillingTestStore, seed productPlanSeed) {
	t.Helper()
	ctx := t.Context()
	account, err := s.CreateAccount(ctx, "product-fee-credits-"+uuid.NewString()+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := s.CreateApp(ctx, App{AccountID: account.ID, Slug: "fee-credits"})
	if err != nil {
		t.Fatal(err)
	}
	grant := map[string]api.ProductFeatureGrant{"export": {MonthlyStarts: 10, UnitPriceMillicents: 1000}}
	catalog, err := s.PutProductCatalog(ctx, account.ID, app.ID, api.ProductCatalogSpec{Currency: "EUR",
		Features: map[string]api.ProductFeature{"export": {Label: "Export", Operation: &api.ProductOperationBinding{Name: "export", Scope: api.DefaultEnvScope}}},
		Plans:    map[string]api.ProductPlan{"pro": {Label: "Pro", Features: grant, MonthlyFeeMillicents: 2900000}}})
	if err != nil {
		t.Fatal(err)
	}
	tenant, _, err := s.CreatePlatformTenant(ctx, account.ID, "fee", "fee", 100)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetProductCustomer(ctx, account.ID, app.ID, api.ProductCustomer{TenantID: tenant.ID, Plan: "pro"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	lastMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -1, 0)
	seed(account.ID, app.ID, tenant.ID, catalog.Revision, "pro", true, lastMonth)
	scope := ProductBillingScope{AccountID: account.ID, AppID: app.ID, TenantID: tenant.ID, Period: lastMonth.Format("2006-01")}

	credit := func(id string, amount int64) (api.ProductBillingDocument, error) {
		return s.CreditProductReceipt(ctx, scope, api.ProductCreditRequest{ID: id, TenantID: tenant.ID, Target: api.ProductCreditTargetFee,
			AmountMillicents: amount, Reason: "goodwill credit"})
	}
	if _, err := credit(uuid.NewString(), 1000); !errors.Is(err, ErrConflict) {
		t.Fatalf("fee credit before finalization: %v", err)
	}
	review, err := s.ReviewProductBilling(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	statement, err := s.FinalizeProductBilling(ctx, scope, review.ReviewHash)
	if err != nil {
		t.Fatal(err)
	}
	fee := productStatementFeeMillicents(statement)
	if fee <= 0 || fee > 2900000 {
		t.Fatalf("statement fee = %d: %+v", fee, statement.Snapshot)
	}

	// Invalid shapes: a fee credit names no run; an unknown target.
	for _, req := range []api.ProductCreditRequest{
		{ID: uuid.NewString(), TenantID: tenant.ID, Target: api.ProductCreditTargetFee, OperationID: uuid.NewString(), AmountMillicents: 1, Reason: "x"},
		{ID: uuid.NewString(), TenantID: tenant.ID, Target: "plan", AmountMillicents: 1, Reason: "x"},
		{ID: uuid.NewString(), TenantID: tenant.ID, AmountMillicents: 1, Reason: "x"},
	} {
		if _, err := s.CreditProductReceipt(ctx, scope, req); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("credit %+v: %v", req, err)
		}
	}

	part, err := credit(uuid.NewString(), fee/2)
	if err != nil || part.CreditTarget != api.ProductCreditTargetFee || part.OperationID != "" || part.StatementID != statement.ID || part.AmountMillicents != -(fee/2) {
		t.Fatalf("partial fee credit = %+v %v", part, err)
	}
	again, err := s.CreditProductReceipt(ctx, scope, api.ProductCreditRequest{ID: part.ID, TenantID: tenant.ID, Target: api.ProductCreditTargetFee, AmountMillicents: fee / 2, Reason: "goodwill credit"})
	if err != nil || again.ID != part.ID {
		t.Fatalf("fee credit retry = %+v %v", again, err)
	}
	if _, err := s.CreditProductReceipt(ctx, scope, api.ProductCreditRequest{ID: part.ID, TenantID: tenant.ID, AmountMillicents: fee / 2, Reason: "goodwill credit", OperationID: uuid.NewString()}); !errors.Is(err, ErrConflict) {
		t.Fatalf("fee credit identity reused as a run credit: %v", err)
	}

	// Two concurrent credits for the rest: only one fits.
	rest := fee - fee/2
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for range 2 {
		wg.Go(func() {
			_, err := credit(uuid.NewString(), rest)
			results <- err
		})
	}
	wg.Wait()
	close(results)
	won := 0
	for err := range results {
		switch {
		case err == nil:
			won++
		case !errors.Is(err, ErrConflict):
			t.Fatalf("concurrent fee credit: %v", err)
		}
	}
	if won != 1 {
		t.Fatalf("concurrent fee credits over-credited: %d succeeded", won)
	}
	if _, err := credit(uuid.NewString(), 1); !errors.Is(err, ErrConflict) {
		t.Fatalf("credit beyond the fee: %v", err)
	}
	docs, err := s.ListProductBillingDocuments(ctx, scope, "")
	if err != nil {
		t.Fatal(err)
	}
	var credited int64
	for _, doc := range docs.Documents {
		if doc.Kind == "credit_note" {
			if doc.CreditTarget != api.ProductCreditTargetFee {
				t.Fatalf("listed credit note target = %q", doc.CreditTarget)
			}
			credited -= doc.AmountMillicents
		}
	}
	if credited != fee {
		t.Fatalf("fee credits add up to %d; want %d", credited, fee)
	}
}
