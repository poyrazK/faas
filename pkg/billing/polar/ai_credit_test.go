// adr: 20261223123851

package polar

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestAICreditPacksConfig(t *testing.T) {
	for value, ok := range map[string]bool{
		"": true, "1000=pack-10": true, " 5000=pack-50 , 1000=pack-10 ": true,
		"1000": false, "=pack": false, "0=pack": false, "-5=pack": false, "10.5=pack": false,
		"1000=a,1000=b": false, "1000=a,2000=a": false, "1000=pro-product": false,
	} {
		cfg := testConfig("http://example.test")
		cfg.AICreditPacks = value
		if _, err := NewProvider(cfg, nil); (err == nil) != ok {
			t.Errorf("%q: err = %v, want ok=%t", value, err, ok)
		}
	}
}

func TestAICreditCheckoutAndValidation(t *testing.T) {
	var sent map[string]any
	product := `{"id":"pack-10","is_recurring":false,"is_archived":false,"prices":[{"amount_type":"fixed","price_currency":"usd","price_amount":1000}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, product)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&sent)
		_, _ = io.WriteString(w, `{"id":"checkout-1","url":"https://pay.test/1"}`)
	}))
	defer server.Close()
	cfg := testConfig(server.URL)
	cfg.AICreditPacks = "5000=pack-50,1000=pack-10"
	p, err := NewProvider(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if packs := p.AICreditPacks(); !slices.Equal(packs, []int64{1000, 5000}) {
		t.Fatalf("packs = %v", packs)
	}
	acct := state.Account{ID: "account-1", ProviderCustomerID: "customer-1"}
	url, err := p.CreateAICreditCheckout(context.Background(), acct, 1000)
	if err != nil || url != "https://pay.test/1" || sent["customer_id"] != "customer-1" || sent["allow_discount_codes"] != false {
		t.Fatalf("checkout = %q %v, sent %v", url, err, sent)
	}
	if _, err := p.CreateAICreditCheckout(context.Background(), acct, 7); err == nil {
		t.Fatal("an unknown pack started a checkout")
	}
	if _, err := p.CreateAICreditCheckout(context.Background(), state.Account{ID: "account-1"}, 1000); err == nil {
		t.Fatal("a checkout without a bound customer could be paid and never credited")
	}
	delete(p.aiCreditPacks, 5000)
	if err := p.validateAICreditPacks(context.Background()); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]string{
		"recurring":   `{"id":"pack-10","is_recurring":true,"prices":[{"amount_type":"fixed","price_currency":"usd","price_amount":1000}]}`,
		"other price": `{"id":"pack-10","prices":[{"amount_type":"fixed","price_currency":"usd","price_amount":900}]}`,
		"no price":    `{"id":"pack-10","prices":[]}`,
	} {
		product = bad
		if p.validateAICreditPacks(context.Background()) == nil {
			t.Errorf("%s product passed", name)
		}
	}
}

func TestVerifyWebhookMarksAICreditOrders(t *testing.T) {
	cfg := testConfig("http://example.test")
	cfg.AICreditPacks = "1000=pack-10"
	p, err := NewProvider(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, body string
		wantType   billing.EventType
		pack       int64
	}{
		{"paid", `{"type":"order.paid","data":{"id":"o1","customer_id":"c1","product_id":"pack-10","total_amount":1200,"currency":"usd","metadata":{"faas_account_id":"account-1"}}}`, billing.EventPaymentSucceeded, 1000},
		{"created", `{"type":"order.created","data":{"id":"o1","customer_id":"c1","product_id":"pack-10","currency":"usd","metadata":{"faas_account_id":"account-1"}}}`, billing.EventUnknown, 1000},
		{"pack no longer sold", `{"type":"order.paid","data":{"id":"o3","customer_id":"c1","product_id":"old-pack","total_amount":2400,"currency":"usd","metadata":{"faas_account_id":"account-1","faas_ai_credit_cents":"2000"}}}`, billing.EventPaymentSucceeded, 2000},
		{"plan order", `{"type":"order.paid","data":{"id":"o2","customer_id":"c1","product_id":"pro-product","total_amount":2000,"currency":"usd"}}`, billing.EventPaymentSucceeded, 0},
		{"refunded order", `{"type":"order.refunded","data":{"id":"o1","customer_id":"c1","product_id":"pack-10","refunded_amount":1000,"currency":"usd"}}`, billing.EventRefundProcessed, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			when, body := time.Now().UTC(), []byte(tc.body)
			ev, err := p.VerifyWebhook(body, map[string]string{"webhook-id": tc.name, "webhook-timestamp": strconv.FormatInt(when.Unix(), 10),
				"webhook-signature": SignForTest(body, "webhook-secret", tc.name, when)}, 5*time.Minute)
			if err != nil || ev.Type != tc.wantType || ev.AICreditPackCents != tc.pack || ev.PlanID != "" && tc.pack > 0 {
				t.Fatalf("event = %+v, %v", ev, err)
			}
			// The mark keeps the invoice out of referral first payments.
			if marked := ev.Invoice.Details.AICreditPack; marked != (tc.name != "plan order") {
				t.Fatalf("invoice marked as a credit pack = %t", marked)
			}
			if tc.pack > 0 && ev.AICreditAccountID != "account-1" {
				t.Fatalf("account = %q", ev.AICreditAccountID)
			}
		})
	}
}
