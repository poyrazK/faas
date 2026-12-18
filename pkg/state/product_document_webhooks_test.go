// ADR-20261217075549: a statement and a credit note each reach the product
// app's webhooks that name them once, in memory and Postgres alike, and a
// credit's reason never leaves the ledger.
package state

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

type productDocumentWebhookTestStore interface {
	productBillingTestStore
	CreateAppWebhook(ctx context.Context, w AppWebhook) (AppWebhook, error)
	ListAppWebhookDeliveries(ctx context.Context, appID, webhookID string, pageSize int, pageToken string) ([]AppWebhookDelivery, string, error)
}

func TestProductDocumentWebhooksMemory(t *testing.T) {
	s := NewMemStore()
	insert := func(op Operation) { s.mu.Lock(); defer s.mu.Unlock(); s.insertProductOperationLocked(op) }
	settle := func(op Operation) { s.mu.Lock(); defer s.mu.Unlock(); s.settleProductOperationLocked(op) }
	productDocumentWebhooksContract(t, s, seedProductBilling(t, s, insert, settle))
}

func productDocumentWebhooksContract(t *testing.T, s productDocumentWebhookTestStore, f productBillingFixture) {
	t.Helper()
	ctx := t.Context()
	scope := f.scope
	hook, err := s.CreateAppWebhook(ctx, AppWebhook{AppID: scope.AppID, AccountID: scope.AccountID, TargetURL: "https://owner.example/billing",
		SecretSealed: []byte("sealed"), EventFilter: []string{api.ProductEventStatementIssued, api.ProductEventCreditIssued}, Enabled: true, Scope: AppWebhookScopeApp})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"unknown", "expired"} {
		if _, err := s.WaiveProductReceipt(ctx, scope, f.ops[name].ID, "internal pilot write-off"); err != nil {
			t.Fatal(err)
		}
	}
	review, err := s.ReviewProductBilling(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	var statement api.ProductBillingDocument
	for range 2 { // a finalize retry returns the statement and publishes nothing
		if statement, err = s.FinalizeProductBilling(ctx, scope, review.ReviewHash); err != nil {
			t.Fatal(err)
		}
	}
	req := api.ProductCreditRequest{ID: uuid.NewString(), TenantID: scope.TenantID, OperationID: f.ops["success"].ID, AmountMillicents: 5000, Reason: "private goodwill note"}
	var credit api.ProductBillingDocument
	for range 2 { // so does a credit retry
		if credit, err = s.CreditProductReceipt(ctx, scope, req); err != nil {
			t.Fatal(err)
		}
	}

	deliveries, _, err := s.ListAppWebhookDeliveries(ctx, scope.AppID, hook.ID, 100, "")
	if err != nil {
		t.Fatal(err)
	}
	var events []string
	got := map[string]map[string]any{}
	for _, d := range deliveries {
		events = append(events, string(d.Event))
		if slices.Contains(events[:len(events)-1], string(d.Event)) {
			continue
		}
		var data map[string]any
		if err := json.Unmarshal(d.Payload, &data); err != nil {
			t.Fatal(d.Event, err)
		}
		got[string(d.Event)] = data
	}
	slices.Sort(events)
	if want := []string{api.ProductEventCreditIssued, api.ProductEventStatementIssued}; !slices.Equal(events, want) {
		t.Fatalf("billing webhook got %v, want %v", events, want)
	}
	if d := got[api.ProductEventStatementIssued]; d["statement_id"] != statement.ID || d["tenant_id"] != scope.TenantID || d["app_id"] != scope.AppID ||
		d["period"] != scope.Period || d["currency"] != "EUR" || d["amount_millicents"] != float64(35000) {
		t.Fatalf("statement.issued payload: %v", d)
	}
	d := got[api.ProductEventCreditIssued]
	if d["credit_id"] != credit.ID || d["statement_id"] != statement.ID || d["operation_id"] != req.OperationID || d["target"] != string(api.ProductCreditTargetRun) ||
		d["amount_millicents"] != float64(-5000) || d["tenant_id"] != scope.TenantID || d["period"] != scope.Period || d["currency"] != "EUR" {
		t.Fatalf("credit.issued payload: %v", d)
	}
	if _, ok := d["reason"]; ok {
		t.Fatalf("credit.issued carries the reason: %v", d)
	}
	if raw, _ := json.Marshal(d); strings.Contains(string(raw), req.Reason) {
		t.Fatalf("credit.issued leaks the reason text: %s", raw)
	}
}
