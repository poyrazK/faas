package state

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/productcontrol"
)

func TestProductUsagePricingMemory(t *testing.T) {
	s := NewMemStore()
	productUsagePricingContract(t, s, func(op Operation) { s.mu.Lock(); defer s.mu.Unlock(); s.settleProductOperationLocked(op) })
}

// adr: 20261216100339 — a usage-priced start reserves max_units of the
// month and included units from what is left; a success bills the units its
// result reports, at most max_units, beyond its included ones; unused
// reservations return to the month.
func productUsagePricingContract(t *testing.T, s productBillingTestStore, settle func(Operation)) {
	t.Helper()
	ctx := t.Context()
	account, err := s.CreateAccount(ctx, "product-usage-"+uuid.NewString()+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := s.CreateApp(ctx, App{AccountID: account.ID, Slug: "product-usage", Manifest: AppManifest{RevisionPinTTLSeconds: 3600}})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := s.CreateDeployment(ctx, Deployment{AppID: app.ID, Kind: DeploymentKindImage, ImageDigest: "sha256:usage"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MarkDeploymentLive(ctx, dep.ID); err != nil {
		t.Fatal(err)
	}
	tenant, _, err := s.CreatePlatformTenant(ctx, account.ID, "usage", "Usage", 100)
	if err != nil {
		t.Fatal(err)
	}
	def, err := s.PutOperationDefinition(ctx, OperationDefinition{AccountID: account.ID, OperationDefinitionResponse: api.OperationDefinitionResponse{AppID: app.ID, DeploymentID: dep.ID, Scope: dep.Scope,
		Spec: api.OperationDefinitionSpec{Name: "export", Method: "POST", Path: "/exports", Owner: api.OperationOwnerPlatformTenant, ProgressStages: []string{"generating"},
			InputSchema: json.RawMessage(`{"type":"object"}`), OutputSchema: json.RawMessage(`{"type":"object"}`)}}})
	if err != nil {
		t.Fatal(err)
	}
	spec := api.ProductCatalogSpec{Currency: "EUR", Features: map[string]api.ProductFeature{"export": {Label: "Export", DefinitionID: def.ID, Usage: &api.ProductUsageMeter{Unit: "row", ResultField: "rows"}}},
		Plans: map[string]api.ProductPlan{"starter": {Label: "Starter", Features: map[string]api.ProductFeatureGrant{
			"export": {MonthlyStarts: 10, UnitPriceMillicents: 1000, UsagePriceMillicents: 10, IncludedUnits: 100, MonthlyUnits: 500}}}}}
	catalog, err := s.PutProductCatalog(ctx, account.ID, app.ID, spec)
	if err != nil {
		t.Fatal(err)
	}
	customer, err := s.SetProductCustomer(ctx, account.ID, app.ID, api.ProductCustomer{TenantID: tenant.ID, Plan: "starter"})
	if err != nil {
		t.Fatal(err)
	}
	period := productcontrol.Period(time.Now())
	quote := func(starts, included int64) string {
		return productcontrol.Quote(account.ID, app.ID, tenant.ID, "export", catalog, customer, period, starts, included, time.Now())
	}
	admit := func(key, quote string, maxUnits int64) (Operation, error) {
		op, _, err := s.AdmitOperation(ctx, OperationAdmission{AccountID: account.ID, PlatformTenantID: tenant.ID, DefinitionID: def.ID, ProductFeature: "export",
			ProductControlEnabled: true, RequireProductQuote: true, ExpectedProductQuote: quote, ProductMaxUnits: maxUnits, Input: json.RawMessage(`{}`), IdempotencyKey: key})
		return op, err
	}
	finish := func(op Operation, state api.OperationState, result string) {
		op.State, op.UpdatedAt = state, time.Now().UTC()
		op.Result = json.RawMessage(result)
		settle(op)
	}

	for _, max := range []int64{0, -1, api.ProductControlMaxUnitsPerStart + 1} {
		if _, err := admit("bad-max", quote(0, 0), max); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("max_units %d: %v", max, err)
		}
	}
	if _, err := admit("too-many", quote(0, 0), 501); !errors.Is(err, ErrOperationQuota) {
		t.Fatalf("max_units beyond monthly_units: %v", err)
	}
	a, err := admit("a", quote(0, 0), 80)
	if r := a.ProductControl; err != nil || r.MaxUnits != 80 || r.IncludedUnits != 80 || r.UsagePriceMillicents != 10 || r.Unit != "row" || r.ResultField != "rows" {
		t.Fatalf("first usage start: %+v %v", r, err)
	}
	// a holds 80 of the 100 included units: the confirmed quote is stale.
	if _, err := admit("b", quote(1, 0), 300); !errors.Is(err, ErrProductQuoteChanged) {
		t.Fatalf("start on a quote before a took included units: %v", err)
	}
	b, err := admit("b", quote(1, 80), 300)
	if err != nil || b.ProductControl.IncludedUnits != 20 {
		t.Fatalf("second usage start: %+v %v", b.ProductControl, err)
	}
	if _, err := admit("c", quote(2, 100), 200); !errors.Is(err, ErrOperationQuota) {
		t.Fatalf("380 reserved + 200 beyond 500: %v", err)
	}

	finish(a, api.OperationSucceeded, `{"rows":50}`)
	finish(b, api.OperationSucceeded, `{"rows":1000}`)
	// a used 50 of its 80 included units, b was capped at 300: 350 in use,
	// 70 included used.
	c, err := admit("c", quote(2, 70), 150)
	if err != nil || c.ProductControl.IncludedUnits != 30 {
		t.Fatalf("start after settlement returned units: %+v %v", c.ProductControl, err)
	}
	finish(c, api.OperationFailed, `{"rows":150}`)
	d, err := admit("d", quote(3, 70), 10)
	if err != nil || d.ProductControl.IncludedUnits != 10 {
		t.Fatalf("start after a failed run released its units: %+v %v", d.ProductControl, err)
	}
	finish(d, api.OperationSucceeded, `{"rows":"many"}`)

	checks := []struct {
		op               Operation
		units, amount    int64
		reported, capped bool
		resolved         api.OperationState
	}{
		{a, 50, 0, true, false, api.OperationSucceeded},
		{b, 300, 10 * (300 - 20), true, true, api.OperationSucceeded},
		{c, 0, 0, false, false, api.OperationFailed},
		{d, 0, 0, false, false, api.OperationSucceeded},
	}
	for i, want := range checks {
		got, err := s.GetProductReceipt(ctx, account.ID, app.ID, want.op.ID)
		r := got.Receipt
		if err != nil || got.ResolvedState != want.resolved || r.Units != want.units || r.UsageAmountMillicents != want.amount || r.UnitsReported != want.reported || r.UnitsCapped != want.capped {
			t.Fatalf("receipt %d: %+v %v", i, got.ProductReceiptEvidence, err)
		}
	}

	usage, err := s.GetProductUsage(ctx, account.ID, app.ID, tenant.ID, period)
	if err != nil || len(usage.Lines) != 1 || usage.Lines[0].Units != 350 || usage.Lines[0].UsageAmountMillicents != 2800 || usage.Lines[0].AmountMillicents != 3*1000+2800 ||
		usage.UnitsInUse["export"] != 350 || usage.IncludedUnitsUsed["export"] != 70 {
		t.Fatalf("usage: %+v %v", usage, err)
	}
	review, err := s.ReviewProductBilling(ctx, ProductBillingScope{AccountID: account.ID, AppID: app.ID, TenantID: tenant.ID, Period: period})
	if err != nil || len(review.Lines) != 1 || review.AmountMillicents != 5800 {
		t.Fatalf("review: %+v %v", review, err)
	}
	if l := review.Lines[0]; l.Unit != "row" || l.UsagePriceMillicents != 10 || l.Units != 350 || l.IncludedUnits != 70 || l.UsageAmountMillicents != 2800 || l.Succeeded != 3 {
		t.Fatalf("review line: %+v", l)
	}
}
