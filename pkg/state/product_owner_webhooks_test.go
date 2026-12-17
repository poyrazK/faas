// ADR-20261217075549: memory and Postgres deliver Product Control events to
// the product app's webhooks that name them, alike.
package state

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

type productWebhookTestStore interface {
	productKeyTestStore
	CreateAppWebhook(ctx context.Context, w AppWebhook) (AppWebhook, error)
	ListAppWebhookDeliveries(ctx context.Context, appID, webhookID string, pageSize int, pageToken string) ([]AppWebhookDelivery, string, error)
}

func TestProductOwnerWebhooksMemory(t *testing.T) { productOwnerWebhooksContract(t, NewMemStore()) }

func productOwnerWebhooksContract(t *testing.T, s productWebhookTestStore) {
	t.Helper()
	ctx := t.Context()
	f := newProductPlanFixture(ctx, t, s)
	hook := func(target string, filter []string) AppWebhook {
		w, err := s.CreateAppWebhook(ctx, AppWebhook{AppID: f.scope.AppID, AccountID: f.scope.AccountID, TargetURL: target,
			SecretSealed: []byte("sealed"), EventFilter: filter, Enabled: true, Scope: AppWebhookScopeApp})
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	named := hook("https://owner.example/product", api.ProductWebhookEvents)
	wildcard := hook("https://owner.example/all", nil)

	f.customer.Plan = "pro"
	if _, err := s.SetProductCustomer(ctx, f.scope.AccountID, f.scope.AppID, f.customer); err != nil {
		t.Fatal(err)
	}
	one := int64(1)
	now := time.Now().UTC().Truncate(time.Second)
	rec, _ := productKeyRecord(t, f, now, func(k *api.ProductCustomerKey) { k.MonthlyStarts = &one })
	if _, err := s.CreateProductCustomerKey(ctx, rec); err != nil {
		t.Fatal(err)
	}
	next, _ := productKeyRecord(t, f, now, func(k *api.ProductCustomerKey) { k.ReplacesKeyID = rec.Key.ID; k.MonthlyStarts = &one })
	if _, err := s.CreateProductCustomerKey(ctx, next); err != nil {
		t.Fatal(err)
	}
	admit := func() (Operation, error) {
		a := f.admission
		a.IdempotencyKey, a.ProductCustomerKeyID = uuid.NewString(), next.Key.ID
		op, _, err := s.AdmitOperation(ctx, a)
		return op, err
	}
	op, err := admit()
	if err != nil {
		t.Fatal(err)
	}
	for range 2 { // the second refusal of the month publishes nothing
		if _, err = admit(); !errors.Is(err, ErrOperationQuota) {
			t.Fatalf("key cap: %v", err)
		}
	}
	if _, err = s.CancelOperation(ctx, f.scope.AccountID, f.scope.TenantID, op.ID, op.Generation); err != nil {
		t.Fatal(err)
	}
	if _, err = s.RevokeProductCustomerKey(ctx, f.scope.AccountID, f.scope.AppID, f.scope.TenantID, rec.Key.ID, api.ProductCustomerKeyRevokedByCustomer, now); err != nil {
		t.Fatal(err)
	}

	got := map[string]map[string]any{}
	deliveries, _, err := s.ListAppWebhookDeliveries(ctx, f.scope.AppID, named.ID, 100, "")
	if err != nil {
		t.Fatal(err)
	}
	var events []string
	for _, d := range deliveries {
		events = append(events, string(d.Event))
		var data map[string]any
		if err := json.Unmarshal(d.Payload, &data); err != nil {
			t.Fatal(d.Event, err)
		}
		got[string(d.Event)] = data
	}
	slices.Sort(events)
	want := []string{api.ProductEventCapReached, api.ProductEventCustomerPlanChanged, api.ProductEventKeyCreated,
		api.ProductEventKeyRevoked, api.ProductEventKeyRotated, api.ProductEventRunFinished}
	slices.Sort(want)
	if !slices.Equal(events, want) {
		t.Fatalf("named webhook got %v, want %v", events, want)
	}
	if k := got[api.ProductEventKeyCreated]; k["key_id"] != rec.Key.ID || k["prefix"] != rec.Key.Prefix || k["name"] != nil || k["tenant_id"] != f.scope.TenantID {
		t.Fatalf("key.created payload: %v", k)
	}
	if k := got[api.ProductEventKeyRotated]; k["replaces_key_id"] != rec.Key.ID {
		t.Fatalf("key.rotated payload: %v", k)
	}
	if k := got[api.ProductEventKeyRevoked]; k["key_id"] != rec.Key.ID || k["revoked_by"] != api.ProductCustomerKeyRevokedByCustomer {
		t.Fatalf("key.revoked payload: %v", k)
	}
	if c := got[api.ProductEventCapReached]; c["cap"] != "product_key_monthly_starts" || c["limit"] != float64(1) || c["customer_key_id"] != next.Key.ID || c["feature"] != "export" {
		t.Fatalf("cap_reached payload: %v", c)
	}
	if r := got[api.ProductEventRunFinished]; r["operation_id"] != op.ID || r["outcome"] != string(api.OperationCancelled) ||
		r["charge_millicents"] != float64(0) || r["customer_key_id"] != next.Key.ID || r["plan"] != "pro" || r["units"] != nil {
		t.Fatalf("run.finished payload: %v", r)
	}
	if p := got[api.ProductEventCustomerPlanChanged]; p["plan"] != "pro" || p["previous_plan"] != "starter" {
		t.Fatalf("plan_changed payload: %v", p)
	}
	all, _, err := s.ListAppWebhookDeliveries(ctx, f.scope.AppID, wildcard.ID, 100, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range all {
		if api.ProductWebhookEvent(string(d.Event)) {
			t.Fatalf("a webhook with no filter got %s", d.Event)
		}
	}
}
