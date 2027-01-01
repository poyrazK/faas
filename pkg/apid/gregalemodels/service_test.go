package gregalemodels

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/aimodels"
	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/state"
)

type fakeStore struct {
	Store
	supplier  *aimodels.SupplierUpdate
	purchases map[string]int64
	refunds   []string
	grants    int
	err       error
}

func (f *fakeStore) PutSupplier(_ context.Context, update aimodels.SupplierUpdate) error {
	f.supplier = &update
	return f.err
}

func (f *fakeStore) Models(context.Context, bool) ([]aimodels.Model, error) {
	return []aimodels.Model{{Name: "open-chat", Supplier: "hidden-supplier", SupplierModel: "vendor/chat", Kind: aimodels.KindChat}}, f.err
}

func (f *fakeStore) Purchase(_ context.Context, account, _, order string, amount, _ int64) error {
	if f.err != nil {
		return f.err
	}
	f.purchases[account+"/"+order] = amount
	return nil
}

func (f *fakeStore) Refund(_ context.Context, _, order, refund string, _ int64) (bool, error) {
	f.refunds = append(f.refunds, order+"/"+refund)
	return true, f.err
}

func (*fakeStore) Balance(context.Context, string) (aimodels.Balance, error) {
	return aimodels.Balance{CreditMillicents: 1000}, nil
}

func (f *fakeStore) Grant(context.Context, string, string, int64, string) (bool, error) {
	f.grants++
	return f.grants == 1, f.err
}

type fakeHost struct{ audits []string }

func (*fakeHost) SealCredential(_ http.ResponseWriter, authorization string) ([]byte, bool) {
	return []byte("sealed:" + authorization), true
}

func (h *fakeHost) Audit(_ context.Context, kind string, _ *string, data map[string]any) {
	for _, value := range data {
		if text, ok := value.(string); ok && strings.Contains(text, "sk-secret") {
			panic("audit holds the supplier key")
		}
	}
	h.audits = append(h.audits, kind)
}

func (*fakeHost) CreditPacks() []int64 { return []int64{1000} }

func (*fakeHost) CreditCheckout(_ context.Context, _ state.Account, cents int64) (string, error) {
	if cents != 1000 {
		return "", ErrNoCheckout
	}
	return "https://pay.test/1", nil
}

func do(handler func(http.ResponseWriter, *http.Request, state.Account), body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPut, "/", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.SetPathValue("supplier", "host-a")
	w := httptest.NewRecorder()
	handler(w, r, state.Account{ID: "acct"})
	return w
}

func TestCustomerRoutes(t *testing.T) {
	enabled := false
	s := &Service{Store: &fakeStore{}, Host: &fakeHost{}, Enabled: func(state.Account) bool { return enabled }}
	if got := do(s.ListModels, ""); got.Code != http.StatusNotFound {
		t.Fatalf("flag off = %d", got.Code)
	}
	enabled = true
	got := do(s.ListModels, "")
	if got.Code != http.StatusOK || !strings.Contains(got.Body.String(), "open-chat") || strings.Contains(got.Body.String(), "vendor") || strings.Contains(got.Body.String(), "hidden") {
		t.Fatalf("models = %d %s", got.Code, got.Body)
	}
	if got := do(s.BuyCredit, `{"pack_cents":1000}`); got.Code != http.StatusCreated || !strings.Contains(got.Body.String(), "https://pay.test/1") {
		t.Fatalf("buy = %d %s", got.Code, got.Body)
	}
	if got := do(s.BuyCredit, `{"pack_cents":7}`); got.Code != http.StatusBadRequest {
		t.Fatalf("unknown pack = %d %s", got.Code, got.Body)
	}
}

func TestPutSupplierSealsTheKey(t *testing.T) {
	store, host := &fakeStore{}, &fakeHost{}
	s := &Service{Store: store, Host: host}
	body := `{"origin":"https://api.host.test/","resale_approval":"contract 7","daily_cost_limit_millicents":100000,"enabled":true%s}`
	if got := do(s.PutSupplier, strings.Replace(body, "%s", `,"api_key":"sk-secret"`, 1)); got.Code != http.StatusNoContent {
		t.Fatalf("put = %d %s", got.Code, got.Body)
	}
	if string(store.supplier.SealedKey) != "sealed:Bearer sk-secret" || store.supplier.Origin != "https://api.host.test" || store.supplier.Name != "host-a" {
		t.Fatalf("stored %+v", store.supplier)
	}
	if do(s.PutSupplier, strings.Replace(body, "%s", "", 1)); store.supplier.SealedKey != nil {
		t.Fatal("an omitted key replaced the stored one")
	}
	if got := do(s.PutSupplier, `{"origin":"http://plain.test","daily_cost_limit_millicents":1}`); got.Code != http.StatusBadRequest {
		t.Fatalf("plain http = %d", got.Code)
	}
}

func TestApplyBillingEvent(t *testing.T) {
	const buyer = "7b0fb2c4-7b0e-4d8e-9a53-0a5a5b9e3a11"
	pack := billing.Event{Type: billing.EventPaymentSucceeded, ChargeID: "order-1", AICreditPackCents: 1000, AICreditAccountID: buyer, AmountCents: 1200}
	refund := billing.Event{Type: billing.EventRefundProcessed, RefundStatus: "succeeded", ProviderRefundID: "refund-1", ChargeID: "order-1", AmountCents: 1200}
	unpaid, pending, unnamed := pack, refund, pack
	unpaid.Type, pending.RefundStatus, unnamed.AICreditAccountID = billing.EventUnknown, "pending", ""
	for _, tc := range []struct {
		name     string
		event    billing.Event
		storeErr error
		done     bool
		wantErr  bool
		credited string
		refunds  int
	}{
		{"paid pack credits the pack value, not the taxed total", pack, nil, true, false, buyer + "/order-1", 0},
		{"unpaid pack order", unpaid, nil, true, false, "", 0},
		{"order without metadata credits the customer's account", unnamed, nil, true, false, "customer-account/order-1", 0},
		{"deleted account is acknowledged", pack, aimodels.ErrConflict, true, false, "", 0},
		{"database failure is retried", pack, errors.New("down"), true, true, "", 0},
		{"refund goes on to the refund records", refund, nil, false, false, "", 1},
		{"pending refund", pending, nil, false, false, "", 0},
		{"subscription payment", billing.Event{Type: billing.EventPaymentSucceeded, ChargeID: "order-2"}, nil, false, false, "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeStore{purchases: map[string]int64{}, err: tc.storeErr}
			done, err := (&Service{Store: store, Host: &fakeHost{}}).ApplyBillingEvent(context.Background(), "polar", "customer-account", tc.event)
			if done != tc.done || (err != nil) != tc.wantErr || len(store.refunds) != tc.refunds {
				t.Fatalf("done=%t err=%v refunds=%v", done, err, store.refunds)
			}
			if tc.credited != "" && store.purchases[tc.credited] != 1_000_000 || tc.credited == "" && len(store.purchases) != 0 {
				t.Fatalf("purchases = %v", store.purchases)
			}
		})
	}
}

// A payment by a customer no account has is credited to the account its order
// names, and recorded for a refund when it names none.
func TestCreditPaidByAnUnknownCustomer(t *testing.T) {
	const buyer = "7b0fb2c4-7b0e-4d8e-9a53-0a5a5b9e3a11"
	for named, want := range map[string]string{buyer: "ai_model.credit_purchased", "": aimodels.EventPurchaseUnmatched} {
		store, host := &fakeStore{purchases: map[string]int64{}}, &fakeHost{}
		event := billing.Event{Type: billing.EventPaymentSucceeded, ChargeID: "order-1", AICreditPackCents: 1000, AICreditAccountID: named, AmountCents: 1200}
		done, err := (&Service{Store: store, Host: host}).ApplyBillingEvent(context.Background(), "polar", "", event)
		if !done || err != nil || !slices.Equal(host.audits, []string{want}) || (len(store.purchases) == 1) != (named != "") {
			t.Errorf("named %q: done=%t err=%v events=%v purchases=%v", named, done, err, host.audits, store.purchases)
		}
	}
}

func TestRepeatedGrantIsReportedAndAuditedOnce(t *testing.T) {
	host := &fakeHost{}
	s := &Service{Store: &fakeStore{}, Host: host}
	for _, want := range []string{`"already_granted":false`, `"already_granted":true`} {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"amount_millicents":1000,"note":"pilot"}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Idempotency-Key", "g1")
		r.SetPathValue("id", "7b0fb2c4-7b0e-4d8e-9a53-0a5a5b9e3a11")
		w := httptest.NewRecorder()
		s.GrantCredit(w, r, state.Account{ID: "operator"})
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("grant = %d %s, want %s", w.Code, w.Body, want)
		}
	}
	if len(host.audits) != 1 {
		t.Fatalf("audits = %v", host.audits)
	}
}
