// spec: §10
package polar

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/httpjson"
	"github.com/onebox-faas/faas/pkg/state"
)

type fakeUsageDedupe struct {
	mu   sync.Mutex
	seen map[string]bool
}

func (d *fakeUsageDedupe) HasStripePushHour(_ context.Context, accountID string, hour time.Time) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.seen[accountID+hour.UTC().Format(time.RFC3339)], nil
}

func (d *fakeUsageDedupe) RecordStripePushHour(_ context.Context, accountID string, hour time.Time) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.seen[accountID+hour.UTC().Format(time.RFC3339)] = true
	return nil
}

func testConfig(baseURL string) Config {
	return Config{
		APIKey:           "polar_test_token",
		WebhookSecret:    base64.StdEncoding.EncodeToString([]byte("webhook-secret")),
		BaseURL:          baseURL,
		HobbyProductID:   "hobby-product",
		ProProductID:     "pro-product",
		ScaleProductID:   "scale-product",
		UsageEventName:   "ram_usage",
		MeterID:          "meter-1",
		ToleranceSeconds: 300,
	}
}

func catalogProductJSON(id string, fixedCents int64) string {
	return `{"id":"` + id + `","recurring_interval":"month","recurring_interval_count":1,"is_recurring":true,"is_archived":false,"prices":[{"amount_type":"fixed","price_currency":"usd","price_amount":` + strconv.FormatInt(fixedCents, 10) + `,"is_archived":false},{"amount_type":"metered_unit","price_currency":"usd","unit_amount":"5","meter_id":"meter-1","cap_amount":null,"is_archived":false}],"benefits":[]}`
}

func catalogMeterJSON() string {
	return `{"id":"meter-1","unit":"scalar","archived_at":null,"filter":{"conjunction":"and","clauses":[{"property":"name","operator":"eq","value":"ram_usage"}]},"aggregation":{"func":"sum","property":"gb_ram_hours"}}`
}

func egressTestConfig(baseURL, mode string) Config {
	cfg := testConfig(baseURL)
	cfg.EgressBillingMode = mode
	cfg.EgressBillingFrom = "2026-09-01T00:00:00Z"
	cfg.EgressUsageEventName = "egress_usage"
	cfg.EgressMeterID = "meter-egress"
	cfg.EgressMillicentsPerGiB = api.EgressOverageMillicentsPerGiB
	cfg.HobbyIncludedEgressGiB = 10
	cfg.ProIncludedEgressGiB = 100
	cfg.ScaleIncludedEgressGiB = 1_000
	return cfg
}

func objectStorageTestConfig(baseURL, mode string) Config {
	cfg := testConfig(baseURL)
	cfg.ObjectStorageBillingMode = mode
	cfg.ObjectStorageBillingFrom = "2026-09-01T00:00:00Z"
	cfg.ObjectStorageUsageEventName = "object_storage_usage"
	cfg.ObjectStorageMeterID = "meter-object-storage"
	return cfg
}

func TestNewProviderRequiresAccessToken(t *testing.T) {
	_, err := NewProvider(Config{}, nil)
	if err == nil || !errors.Is(err, ErrNoAPIKey) {
		t.Fatalf("NewProvider error = %v, want ErrNoAPIKey", err)
	}
}

func TestEgressBillingDefaultsOff(t *testing.T) {
	p, err := NewProvider(testConfig("http://example.test"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if p.Capabilities().Has(billing.CapEgressUsage) {
		t.Fatal("default Polar provider unexpectedly advertises live egress")
	}
	if _, ok := p.MeterUsagePolicy(api.PlanHobby, state.BillingMeterEgress); ok {
		t.Fatal("default Polar provider unexpectedly exposes an egress policy")
	}
}

func TestEgressBillingRejectsIncompleteActivation(t *testing.T) {
	cfg := testConfig("http://example.test")
	cfg.EgressBillingMode = EgressBillingLive
	cfg.EgressBillingFrom = "2026-09-01T00:00:00Z"
	if _, err := NewProvider(cfg, nil); err == nil || !strings.Contains(err.Error(), "egress meter") {
		t.Fatalf("NewProvider error = %v, want incomplete egress config", err)
	}
}

func TestEgressBillingRequiresUTCAlignedActivationHour(t *testing.T) {
	for _, activation := range []string{"", "2026-09-01T00:00:00+05:30"} {
		cfg := egressTestConfig("http://example.test", EgressBillingShadow)
		cfg.EgressBillingFrom = activation
		if _, err := NewProvider(cfg, nil); err == nil || !strings.Contains(err.Error(), "UTC-hour boundary") {
			t.Fatalf("NewProvider activation %q error = %v, want UTC-hour validation", activation, err)
		}
	}
}

func TestObjectStorageBillingDefaultsOff(t *testing.T) {
	p, err := NewProvider(testConfig("http://example.test"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if p.Capabilities().Has(billing.CapObjectStorageUsage) {
		t.Fatal("default Polar provider unexpectedly advertises live object storage billing")
	}
	if _, ok := p.ObjectStorageLineItemPolicy(); ok {
		t.Fatal("default Polar provider unexpectedly exposes an object storage policy")
	}
}

func TestObjectStorageBillingRequiresUTCMonthActivation(t *testing.T) {
	for _, activation := range []string{"", "2026-09-02T00:00:00Z", "2026-09-01T03:00:00+03:00"} {
		cfg := objectStorageTestConfig("http://example.test", ObjectStorageBillingShadow)
		cfg.ObjectStorageBillingFrom = activation
		if _, err := NewProvider(cfg, nil); err == nil || !strings.Contains(err.Error(), "UTC-month boundary") {
			t.Fatalf("NewProvider activation %q error = %v, want UTC-month validation", activation, err)
		}
	}
}

func TestPublishObjectStorageChargeUsesExactMillicentQuantity(t *testing.T) {
	var got usageEvent
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/events/ingest" {
			http.NotFound(w, r)
			return
		}
		var body ingestRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Events) != 1 {
			http.Error(w, "bad event", http.StatusBadRequest)
			return
		}
		got = body.Events[0]
		_, _ = io.WriteString(w, `{"inserted":1,"duplicates":0}`)
	}))
	defer server.Close()

	p, err := NewProvider(objectStorageTestConfig(server.URL, ObjectStorageBillingLive), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Capabilities().Has(billing.CapObjectStorageUsage) {
		t.Fatal("live Polar provider missing object storage capability")
	}
	policy, ok := p.ObjectStorageLineItemPolicy()
	if !ok || policy.Provider != "polar" || policy.Mode != billing.MeterDeliveryLive || !policy.EffectiveFrom.Equal(time.Date(2026, time.September, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("object storage policy = (%+v, %v)", policy, ok)
	}
	period := time.Date(2026, time.September, 1, 0, 0, 0, 0, time.UTC)
	record := state.ObjectStorageBillingRecord{
		ID: "record-1", AccountID: "acct-1", PeriodStart: period, PeriodEnd: period.AddDate(0, 1, 0), Currency: "USD",
		StoredByteHours: 99, RequestCount: 88, EgressBytes: 77, ProviderCostMillicents: 66,
		StorageMillicentsPerGiBMonth: 1000, RequestsMillicentsPerMillion: 2000, EgressMillicentsPerGiB: 3000,
		StorageMillicents: 1200, RequestsMillicents: 34, EgressMillicents: 5, TotalMillicents: 1239,
		FinalizedAt: period.AddDate(0, 1, 0).Add(time.Minute),
	}
	at := period.AddDate(0, 1, 0).Add(time.Hour)
	step := billing.ObjectStorageChargeStep{AccountID: "acct-1", PeriodStart: period, DeliveredMillicents: 400, TargetMillicents: 1000, At: at, Record: &record}
	for _, bad := range []billing.ObjectStorageChargeStep{
		{AccountID: "acct-1", PeriodStart: period, DeliveredMillicents: 400, TargetMillicents: 400, At: at},
		{AccountID: "acct-1", PeriodStart: period.Add(time.Hour), DeliveredMillicents: 0, TargetMillicents: 1, At: at},
		{AccountID: "acct-2", PeriodStart: period, DeliveredMillicents: 0, TargetMillicents: 1, At: at, Record: &record},
	} {
		if err := p.PublishObjectStorageCharge(context.Background(), bad); err == nil {
			t.Fatalf("invalid step %+v was published", bad)
		}
	}
	// ADR-1320 and ADR-20261027093220: the overage cap held the month to 1000
	// of 1239 millicents, and 400 were billed in daily steps, so the
	// month-close step bills 600.
	if err := p.PublishObjectStorageCharge(context.Background(), step); err != nil {
		t.Fatal(err)
	}
	if got.Name != "object_storage_usage" || got.ExternalID != "faas-object-storage-acct-1-2026-09-1000" || got.ExternalCustomerID != "acct-1" || got.Timestamp != at.Format(time.RFC3339) {
		t.Fatalf("object storage event = %+v", got)
	}
	if got.Metadata["charge_millicents"] != float64(600) || got.Metadata["cumulative_millicents"] != float64(1000) || got.Metadata["previous_millicents"] != float64(400) ||
		got.Metadata["uncapped_millicents"] != float64(1239) || got.Metadata["storage_millicents"] != float64(1200) || got.Metadata["billing_record_id"] != "record-1" {
		t.Fatalf("object storage event metadata = %+v", got.Metadata)
	}
	// A daily step carries no record.
	step.Record, step.DeliveredMillicents, step.TargetMillicents = nil, 0, 400
	if err := p.PublishObjectStorageCharge(context.Background(), step); err != nil {
		t.Fatal(err)
	}
	if _, ok := got.Metadata["billing_record_id"]; ok || got.ExternalID != "faas-object-storage-acct-1-2026-09-400" || got.Metadata["charge_millicents"] != float64(400) {
		t.Fatalf("daily object storage event = %+v", got)
	}
}

func TestObjectStorageShadowCannotPublish(t *testing.T) {
	p, err := NewProvider(objectStorageTestConfig("http://example.test", ObjectStorageBillingShadow), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.PublishObjectStorageCharge(context.Background(), billing.ObjectStorageChargeStep{}); err == nil || !strings.Contains(err.Error(), "not live") {
		t.Fatalf("shadow publish error = %v", err)
	}
}

func TestPushMeterUsageRecordRequiresLiveAndUsesDistinctEvent(t *testing.T) {
	var got usageEvent
	var handlerErr error
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body ingestRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			handlerErr = err
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if len(body.Events) != 1 {
			handlerErr = fmt.Errorf("events = %d, want 1", len(body.Events))
			http.Error(w, handlerErr.Error(), http.StatusBadRequest)
			return
		}
		got = body.Events[0]
		_, _ = io.WriteString(w, `{"inserted":1,"duplicates":0}`)
	}))
	defer server.Close()

	p, err := NewProvider(egressTestConfig(server.URL, EgressBillingLive), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Capabilities().Has(billing.CapEgressUsage) {
		t.Fatal("live Polar provider missing egress capability")
	}
	policy, ok := p.MeterUsagePolicy(api.PlanHobby, state.BillingMeterEgress)
	if !ok || policy.Mode != billing.MeterDeliveryLive || policy.IncludedQuantity != 10*(1<<30) || policy.MillicentsPerUnit != 3_000 {
		t.Fatalf("egress policy = (%+v, %v)", policy, ok)
	}
	if cents := billing.MeterUsageCents(policy, 3*(1<<30)); cents != 9 {
		t.Fatalf("three-GiB policy cost = %d cents, want 9 at $0.03 per GiB", cents)
	}
	acct := state.Account{ID: "acct-1", ProviderCustomerID: "polar-customer"}
	hour := time.Date(2026, 9, 11, 10, 0, 0, 0, time.UTC)
	p.now = func() time.Time { return hour.Add(65 * time.Minute) }
	if err := p.PushMeterUsageRecord(context.Background(), acct, hour, state.BillingMeterEgress, 3*(1<<30)); err != nil {
		t.Fatal(err)
	}
	if handlerErr != nil {
		t.Fatal(handlerErr)
	}
	if got.Name != "egress_usage" || got.ExternalID != "faas-egress-acct-1-2026-09-11T10:00:00Z" || got.Timestamp != "2026-09-11T11:05:00Z" {
		t.Fatalf("egress event = %+v, want the hourly id stamped at delivery", got)
	}
	if got.Metadata["egress_gib"] != float64(3) {
		t.Fatalf("egress_gib = %#v, want 3", got.Metadata["egress_gib"])
	}
}

// withOrganization serves the access token's organization, which the catalog
// preflight reads first, with multiple subscriptions disallowed.
func withOrganization(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/organizations/" {
			_, _ = io.WriteString(w, `{"items":[{"id":"org-1","subscription_settings":{"allow_multiple_subscriptions":false,"proration_behavior":"invoice"},"customer_portal_settings":{"subscription":{"update_plan":false}}}],"pagination":{"total_count":1,"max_page":1}}`)
			return
		}
		next(w, r)
	}
}

// The preflight refuses an organization that lets a customer hold several
// subscriptions, that charges a portal upgrade only at the next renewal, that
// lets customers switch plans in the portal, or a token that does not name
// exactly one organization.
// adr: 20261029180000, 20261031090658, 20261103131742
func TestEnsurePlanProductsRequiresSingleSubscriptionOrganization(t *testing.T) {
	for name, body := range map[string]string{
		"multiple allowed":     `{"items":[{"id":"org-1","subscription_settings":{"allow_multiple_subscriptions":true,"proration_behavior":"invoice"},"customer_portal_settings":{"subscription":{"update_plan":false}}}]}`,
		"setting missing":      `{"items":[{"id":"org-1","subscription_settings":{}}]}`,
		"upgrade charge later": `{"items":[{"id":"org-1","subscription_settings":{"allow_multiple_subscriptions":false,"proration_behavior":"prorate"},"customer_portal_settings":{"subscription":{"update_plan":false}}}]}`,
		"no organization":      `{"items":[]}`,
		"portal plan switch":   `{"items":[{"id":"org-1","subscription_settings":{"allow_multiple_subscriptions":false,"proration_behavior":"invoice"},"customer_portal_settings":{"subscription":{"update_plan":true}}}]}`,
		"portal setting gone":  `{"items":[{"id":"org-1","subscription_settings":{"allow_multiple_subscriptions":false,"proration_behavior":"invoice"}}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			var catalogReads int
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/organizations/" {
					_, _ = io.WriteString(w, body)
					return
				}
				catalogReads++
				http.NotFound(w, r)
			}))
			defer server.Close()
			p, err := NewProvider(testConfig(server.URL), nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := p.EnsurePlanProducts(context.Background()); err == nil || !strings.Contains(err.Error(), "organization") {
				t.Fatalf("EnsurePlanProducts error = %v, want an organization refusal", err)
			}
			if catalogReads != 0 {
				t.Fatalf("catalog read %d times after the organization refusal", catalogReads)
			}
		})
	}
}

func TestEnsurePlanProductsValidatesSeparateEgressCatalog(t *testing.T) {
	server := httptest.NewServer(withOrganization(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/meters/meter-1":
			_, _ = io.WriteString(w, catalogMeterJSON())
			return
		case "/v1/meters/meter-egress":
			_, _ = io.WriteString(w, `{"id":"meter-egress","unit":"scalar","archived_at":null,"filter":{"conjunction":"and","clauses":[{"property":"name","operator":"eq","value":"egress_usage"}]},"aggregation":{"func":"sum","property":"egress_gib"}}`)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/v1/products/") {
			id := strings.TrimPrefix(r.URL.Path, "/v1/products/")
			fixed := int64(1000)
			switch id {
			case "pro-product":
				fixed = 3000
			case "scale-product":
				fixed = 9900
			}
			product := strings.Replace(catalogProductJSON(id, fixed), `],"benefits"`, `,{"amount_type":"metered_unit","price_currency":"usd","unit_amount":"3","meter_id":"meter-egress","cap_amount":null,"is_archived":false}],"benefits"`, 1)
			_, _ = io.WriteString(w, product)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	for _, mode := range []string{EgressBillingShadow, EgressBillingOff} {
		p, err := NewProvider(egressTestConfig(server.URL, mode), nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := p.EnsurePlanProducts(context.Background()); err != nil {
			t.Fatalf("EnsurePlanProducts mode=%s: %v", mode, err)
		}
		if p.Capabilities().Has(billing.CapEgressUsage) {
			t.Fatalf("%s catalog unexpectedly grants live egress capability", mode)
		}
	}
}

func TestEnsurePlanProductsValidatesObjectStorageCatalog(t *testing.T) {
	server := httptest.NewServer(withOrganization(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/meters/meter-1":
			_, _ = io.WriteString(w, catalogMeterJSON())
			return
		case "/v1/meters/meter-object-storage":
			_, _ = io.WriteString(w, `{"id":"meter-object-storage","unit":"scalar","archived_at":null,"filter":{"conjunction":"and","clauses":[{"property":"name","operator":"eq","value":"object_storage_usage"}]},"aggregation":{"func":"sum","property":"charge_millicents"}}`)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/v1/products/") {
			id := strings.TrimPrefix(r.URL.Path, "/v1/products/")
			fixed := int64(1000)
			switch id {
			case "pro-product":
				fixed = 3000
			case "scale-product":
				fixed = 9900
			}
			product := strings.Replace(catalogProductJSON(id, fixed), `],"benefits"`, `,{"amount_type":"metered_unit","price_currency":"usd","unit_amount":"0.001","meter_id":"meter-object-storage","cap_amount":null,"is_archived":false}],"benefits"`, 1)
			_, _ = io.WriteString(w, product)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	for _, mode := range []string{ObjectStorageBillingShadow, ObjectStorageBillingOff} {
		p, err := NewProvider(objectStorageTestConfig(server.URL, mode), nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := p.EnsurePlanProducts(context.Background()); err != nil {
			t.Fatalf("EnsurePlanProducts mode=%s: %v", mode, err)
		}
		if p.Capabilities().Has(billing.CapObjectStorageUsage) {
			t.Fatalf("%s catalog unexpectedly grants live object storage capability", mode)
		}
	}
}

func sandboxStorageCatalogServer(t *testing.T, withPrice bool, aggregation string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(withOrganization(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/meters/meter-1":
			_, _ = io.WriteString(w, catalogMeterJSON())
			return
		case "/v1/meters/meter-sandbox-storage":
			_, _ = io.WriteString(w, `{"id":"meter-sandbox-storage","unit":"scalar","archived_at":null,"filter":{"conjunction":"and","clauses":[{"property":"name","operator":"eq","value":"faas_sandbox_storage_usage"}]},"aggregation":{"func":"sum","property":"`+aggregation+`"}}`)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/v1/products/") {
			id := strings.TrimPrefix(r.URL.Path, "/v1/products/")
			fixed := int64(1000)
			switch id {
			case "pro-product":
				fixed = 3000
			case "scale-product":
				fixed = 9900
			}
			product := catalogProductJSON(id, fixed)
			if withPrice {
				product = strings.Replace(product, `],"benefits"`, `,{"amount_type":"metered_unit","price_currency":"usd","unit_amount":"0.001","meter_id":"meter-sandbox-storage","cap_amount":null,"is_archived":false}],"benefits"`, 1)
			}
			_, _ = io.WriteString(w, product)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	return server
}

func TestEnsurePlanProductsValidatesSandboxStorageCatalog(t *testing.T) {
	cases := []struct {
		name        string
		mode        string
		withPrice   bool
		aggregation string
		wantErr     string
		wantLive    bool
	}{
		{name: "live with price", mode: SandboxStorageBillingLive, withPrice: true, aggregation: "charge_millicents", wantLive: true},
		{name: "shadow with price", mode: SandboxStorageBillingShadow, withPrice: true, aggregation: "charge_millicents"},
		{name: "off with price", mode: SandboxStorageBillingOff, withPrice: true, aggregation: "charge_millicents"},
		{name: "off without price", mode: SandboxStorageBillingOff, aggregation: "charge_millicents"},
		{name: "live without price", mode: SandboxStorageBillingLive, aggregation: "charge_millicents", wantErr: "one price for each enabled secondary meter"},
		{name: "live wrong meter property", mode: SandboxStorageBillingLive, withPrice: true, aggregation: "gb_ram_hours", wantErr: "meter-sandbox-storage"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := sandboxStorageCatalogServer(t, tc.withPrice, tc.aggregation)
			cfg := testConfig(server.URL)
			cfg.SandboxStorageBillingMode = tc.mode
			cfg.SandboxStorageBillingFrom = "2027-02-01T00:00:00Z"
			cfg.SandboxStorageMeterID = "meter-sandbox-storage"
			p, err := NewProvider(cfg, nil)
			if err != nil {
				t.Fatal(err)
			}
			err = p.EnsurePlanProducts(context.Background())
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("EnsurePlanProducts error = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("EnsurePlanProducts: %v", err)
			}
			if got := p.Capabilities().Has(billing.CapSandboxStorageUsage); got != tc.wantLive {
				t.Fatalf("sandbox storage capability = %v, want %v", got, tc.wantLive)
			}
		})
	}
}

func TestEnsurePlanProductsRequiresConfiguredIDs(t *testing.T) {
	p, err := NewProvider(testConfig("http://example.test"), nil)
	if err != nil {
		t.Fatal(err)
	}
	p.products[api.PlanPro] = ""
	if err := p.EnsurePlanProducts(context.Background()); err == nil || !strings.Contains(err.Error(), "pro") {
		t.Fatalf("EnsurePlanProducts error = %v, want missing pro product", err)
	}
}

func TestEnsurePlanProductsValidatesConfiguredCatalog(t *testing.T) {
	var productRequests int
	server := httptest.NewServer(withOrganization(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/v1/meters/meter-1" {
			_, _ = io.WriteString(w, catalogMeterJSON())
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/v1/products/") {
			http.NotFound(w, r)
			return
		}
		productRequests++
		id := strings.TrimPrefix(r.URL.Path, "/v1/products/")
		fixed := int64(1000)
		switch id {
		case "pro-product":
			fixed = 3000
		case "scale-product":
			fixed = 9900
		}
		_, _ = io.WriteString(w, catalogProductJSON(id, fixed))
	}))
	defer server.Close()
	p, err := NewProvider(testConfig(server.URL), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.EnsurePlanProducts(context.Background()); err != nil {
		t.Fatalf("EnsurePlanProducts: %v", err)
	}
	if productRequests != 3 {
		t.Fatalf("catalog product requests = %d, want 3", productRequests)
	}
	entries := p.ListBillingCatalog(context.Background())
	if len(entries) != 3 {
		t.Fatalf("Polar catalog entries = %d, want 3", len(entries))
	}
	for _, entry := range entries {
		if entry.Kind != api.BillingCatalogKindProduct || entry.Handle == "" {
			t.Errorf("catalog entry = %+v, want a product handle", entry)
		}
		if entry.SyncedAt.IsZero() {
			t.Errorf("catalog entry %s has zero synced_at", entry.Plan)
		}
	}
}

func TestEnsurePlanProductsRejectsWrongPriceBeforeStartup(t *testing.T) {
	server := httptest.NewServer(withOrganization(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/meters/meter-1" {
			_, _ = io.WriteString(w, catalogMeterJSON())
			return
		}
		if strings.HasPrefix(r.URL.Path, "/v1/products/") {
			id := strings.TrimPrefix(r.URL.Path, "/v1/products/")
			_, _ = io.WriteString(w, catalogProductJSON(id, 1))
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	p, err := NewProvider(testConfig(server.URL), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.EnsurePlanProducts(context.Background()); err == nil || !strings.Contains(err.Error(), "fixed price") {
		t.Fatalf("EnsurePlanProducts error = %v, want fixed-price validation", err)
	}
}

func TestEnsurePlanProductsRejectsPolarMeterCredits(t *testing.T) {
	server := httptest.NewServer(withOrganization(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/meters/meter-1" {
			_, _ = io.WriteString(w, catalogMeterJSON())
			return
		}
		if strings.HasPrefix(r.URL.Path, "/v1/products/") {
			id := strings.TrimPrefix(r.URL.Path, "/v1/products/")
			fixed := int64(1000)
			switch id {
			case "pro-product":
				fixed = 3000
			case "scale-product":
				fixed = 9900
			}
			product := strings.Replace(catalogProductJSON(id, fixed), `"benefits":[]`, `"benefits":[{"type":"meter_credit","is_deleted":false}]`, 1)
			_, _ = io.WriteString(w, product)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	p, err := NewProvider(testConfig(server.URL), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.EnsurePlanProducts(context.Background()); err == nil || !strings.Contains(err.Error(), "meter credits") {
		t.Fatalf("EnsurePlanProducts error = %v, want meter-credit validation", err)
	}
}

func TestEnsurePlanProductsRequiresMeterID(t *testing.T) {
	cfg := testConfig("http://example.test")
	cfg.MeterID = ""
	p, err := NewProvider(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.EnsurePlanProducts(context.Background()); err == nil || !strings.Contains(err.Error(), "FAAS_POLAR_METER_ID") {
		t.Fatalf("EnsurePlanProducts error = %v, want meter-id validation", err)
	}
}

func TestVerifyWebhookAcceptsRawPolarSecret(t *testing.T) {
	cfg := testConfig("http://example.test")
	cfg.WebhookSecret = "polar_whs_test_secret"
	p, err := NewProvider(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	when := time.Now().UTC()
	body := []byte(`{"type":"order.paid","data":{"id":"order-raw","customer_id":"customer-1","total_amount":100,"currency":"usd"}}`)
	headers := map[string]string{
		"webhook-id":        "raw-1",
		"webhook-timestamp": strconv.FormatInt(when.Unix(), 10),
		"webhook-signature": SignForTest(body, cfg.WebhookSecret, "raw-1", when),
	}
	ev, err := p.VerifyWebhook(body, headers, 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if ev.Invoice == nil || ev.Invoice.ProviderInvoiceID != "order-raw" || ev.Invoice.Status != "paid" {
		t.Fatalf("invoice projection = %+v, want paid order", ev.Invoice)
	}
}

func TestVerifyWebhookProjectsPolarOrderInvoice(t *testing.T) {
	p, err := NewProvider(testConfig("http://example.test"), nil)
	if err != nil {
		t.Fatal(err)
	}
	when := time.Now().UTC()
	body := []byte(`{"type":"order.created","data":{"id":"order-1","customer_id":"customer-1","invoice_number":"INV-1","status":"pending","paid":false,"subtotal_amount":900,"tax_amount":100,"total_amount":1000,"currency":"usd","current_period_start":"2026-08-01T00:00:00Z","current_period_end":"2026-09-01T00:00:00Z","is_invoice_generated":false}}`)
	headers := map[string]string{
		"webhook-id":        "invoice-1",
		"webhook-timestamp": strconv.FormatInt(when.Unix(), 10),
		"webhook-signature": SignForTest(body, "webhook-secret", "invoice-1", when),
	}
	ev, err := p.VerifyWebhook(body, headers, 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if ev.Type != billing.EventUnknown {
		t.Fatalf("order.created type = %v, want unknown state transition", ev.Type)
	}
	inv := ev.Invoice
	if inv == nil || inv.ProviderInvoiceID != "order-1" || inv.Number != "INV-1" || inv.Status != "open" || inv.SubtotalCents != 900 || inv.TaxCents != 100 || inv.TotalCents != 1000 || inv.AmountPaidCents != 0 || inv.PDFAvailable {
		t.Fatalf("invoice projection = %+v", inv)
	}
	if !inv.PeriodStart.Equal(time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)) || !inv.PeriodEnd.Equal(time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("invoice period = %v..%v", inv.PeriodStart, inv.PeriodEnd)
	}
}

func TestDoJSONRetriesTransientResponses(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer server.Close()
	p, err := NewProvider(testConfig(server.URL), nil)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]bool
	if err := p.doJSON(context.Background(), http.MethodPost, "/v1/retry", map[string]string{"x": "y"}, &out, "retry-key"); err != nil {
		t.Fatalf("doJSON: %v", err)
	}
	if calls != 3 || !out["ok"] {
		t.Fatalf("calls=%d out=%v, want three attempts and ok response", calls, out)
	}
}

func TestDoJSONRejectsOversizedResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"data":"`+strings.Repeat("x", maxResponseBody)+`"}`)
	}))
	defer server.Close()
	p, err := NewProvider(testConfig(server.URL), nil)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	err = p.doJSON(context.Background(), http.MethodGet, "/v1/large", nil, &out, "")
	if !errors.Is(err, httpjson.ErrResponseTooLarge) {
		t.Fatalf("doJSON oversized error = %v, want ErrResponseTooLarge", err)
	}
}

func TestCreateCustomerAndCheckout(t *testing.T) {
	var mu sync.Mutex
	var methods []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		methods = append(methods, r.Method+" "+r.URL.Path)
		mu.Unlock()
		if r.URL.Path == "/v1/customers/external/acct-1" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.URL.Path == "/v1/customers" {
			if r.Header.Get("Authorization") != "Bearer polar_test_token" {
				t.Error("missing Polar bearer token")
			}
			_, _ = io.WriteString(w, `{"id":"customer-1","external_id":"acct-1"}`)
			return
		}
		if r.URL.Path == "/v1/checkouts" {
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if body["external_customer_id"] != "acct-1" {
				t.Errorf("external_customer_id = %v", body["external_customer_id"])
			}
			products := body["products"].([]any)
			if len(products) != 1 || products[0] != "hobby-product" {
				t.Errorf("products = %v", products)
			}
			_, _ = io.WriteString(w, `{"id":"checkout-1","url":"https://checkout.polar.test/1"}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	p, err := NewProvider(testConfig(server.URL), nil)
	if err != nil {
		t.Fatal(err)
	}
	acct := state.Account{ID: "acct-1", Email: "dev@example.com"}
	customerID, err := p.CreateCustomer(context.Background(), acct)
	if err != nil || customerID != "customer-1" {
		t.Fatalf("CreateCustomer = %q, %v", customerID, err)
	}
	txID, checkoutURL, err := p.CreateUpgradeTransaction(context.Background(), state.Account{
		ID: "acct-1", Email: "dev@example.com", ProviderCustomerID: customerID,
	}, api.PlanHobby)
	if err != nil || txID != "checkout-1" || checkoutURL == "" {
		t.Fatalf("CreateUpgradeTransaction = %q, %q, %v", txID, checkoutURL, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(methods) != 3 || methods[0] != "GET /v1/customers/external/acct-1" || methods[1] != "POST /v1/customers" || methods[2] != "POST /v1/checkouts" {
		t.Fatalf("request sequence = %v", methods)
	}
}

func TestCreateCustomerPortalSession(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/customer-sessions" {
			http.NotFound(w, r)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer polar_test_token" {
			t.Errorf("authorization = %q, want bearer token", got)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body["external_customer_id"] != "acct-1" {
			t.Errorf("external_customer_id = %v, want acct-1", body["external_customer_id"])
		}
		if body["return_url"] != "https://app.example.com/billing" {
			t.Errorf("return_url = %v, want app URL", body["return_url"])
		}
		_, _ = io.WriteString(w, `{"customer_portal_url":"https://polar.test/portal/session-1"}`)
	}))
	defer server.Close()

	p, err := NewProvider(testConfig(server.URL), nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := p.CreateCustomerPortalSession(context.Background(), state.Account{ID: "acct-1"}, "https://app.example.com/billing")
	if err != nil {
		t.Fatalf("CreateCustomerPortalSession: %v", err)
	}
	if got != "https://polar.test/portal/session-1" {
		t.Fatalf("portal URL = %q, want Polar session URL", got)
	}
}

func TestChangeSubscriptionPlanSchedulesNextPeriodUpdate(t *testing.T) {
	var gotIdempotency string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch || r.URL.Path != "/v1/subscriptions/sub-1" {
			http.NotFound(w, r)
			return
		}
		gotIdempotency = r.Header.Get("Idempotency-Key")
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body["product_id"] != "pro-product" || body["proration_behavior"] != "next_period" {
			t.Fatalf("subscription update body = %v", body)
		}
		_, _ = io.WriteString(w, `{"id":"sub-1","current_period_end":"2026-09-30T00:00:00Z","pending_update":{"applies_at":"2026-09-30T00:00:00Z"}}`)
	}))
	defer server.Close()

	p, err := NewProvider(testConfig(server.URL), nil)
	if err != nil {
		t.Fatal(err)
	}
	effectiveAt, err := p.ChangeSubscriptionPlan(context.Background(), state.Account{
		ID: "acct-1", Plan: api.PlanScale, StripeSubscriptionItem: "sub-1",
	}, api.PlanPro)
	if err != nil {
		t.Fatalf("ChangeSubscriptionPlan: %v", err)
	}
	want := time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC)
	if !effectiveAt.Equal(want) {
		t.Fatalf("effective_at = %v, want %v", effectiveAt, want)
	}
	if gotIdempotency != "faas-plan-change-acct-1-pro" {
		t.Fatalf("idempotency key = %q", gotIdempotency)
	}
}

// apid compares a webhook delivery with the subscription's current state
// (Hunt 17 H17-1), so the read must report the live status and plan.
func TestSubscriptionStateReadsCurrentStatusAndPlan(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/subscriptions/sub-1":
			_, _ = io.WriteString(w, `{"id":"sub-1","status":"Active","product_id":"pro-product"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/subscriptions/sub-other":
			_, _ = io.WriteString(w, `{"id":"sub-other","status":"past_due","product_id":"unknown-product"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	p, err := NewProvider(testConfig(server.URL), nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := p.SubscriptionState(context.Background(), "sub-1")
	if err != nil {
		t.Fatalf("SubscriptionState: %v", err)
	}
	if got.Status != billing.SubscriptionStatusActive || got.PlanID != string(api.PlanPro) {
		t.Fatalf("state = %+v, want active pro", got)
	}
	got, err = p.SubscriptionState(context.Background(), "sub-other")
	if err != nil {
		t.Fatalf("SubscriptionState: %v", err)
	}
	if got.Status != billing.SubscriptionStatusPastDue || got.PlanID != "" {
		t.Fatalf("state = %+v, want past_due with no plan", got)
	}
	if _, err := p.SubscriptionState(context.Background(), "sub-missing"); !errors.Is(err, billing.ErrSubscriptionGone) {
		t.Fatalf("missing subscription error = %v, want ErrSubscriptionGone", err)
	}
	if _, err := p.SubscriptionState(context.Background(), ""); err == nil {
		t.Fatal("an empty subscription id must be an error")
	}
}

func TestReconcileUsageReadsMeterTotal(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/meters/meter-1/quantities" {
			http.NotFound(w, r)
			return
		}
		query := r.URL.Query()
		if query.Get("external_customer_id") != "acct-1" || query.Get("interval") != "hour" || query.Get("timezone") != "UTC" {
			t.Errorf("query = %v", query)
		}
		if query.Get("start_timestamp") == "" || query.Get("end_timestamp") == "" {
			t.Error("reconciliation time range is missing")
		}
		_, _ = io.WriteString(w, `{"quantities":[{"timestamp":"2026-08-31T10:00:00Z","quantity":1.5}],"total":1.5}`)
	}))
	defer server.Close()

	cfg := testConfig(server.URL)
	cfg.MeterID = "meter-1"
	p, err := NewProvider(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 8, 31, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	got, err := p.ReconcileUsage(context.Background(), state.Account{ID: "acct-1"}, start, end)
	if err != nil {
		t.Fatalf("ReconcileUsage: %v", err)
	}
	want := int64(1.5 * float64(billing.SecondsPerGBHour))
	if got != want {
		t.Errorf("ReconcileUsage = %d, want %d", got, want)
	}
	if !p.Capabilities().Has(billing.CapUsageReconcile) {
		t.Fatal("configured meter should advertise CapUsageReconcile")
	}
}

func TestReconcileUsageWithoutMeterIsUnsupported(t *testing.T) {
	cfg := testConfig("http://example.test")
	cfg.MeterID = ""
	p, err := NewProvider(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := p.ReconcileUsage(context.Background(), state.Account{ID: "acct-1"}, time.Now().Add(-time.Hour), time.Now())
	if got != 0 || !errors.Is(err, billing.ErrNotImplemented) {
		t.Fatalf("ReconcileUsage = %d, %v, want 0/ErrNotImplemented", got, err)
	}
	if p.Capabilities().Has(billing.CapUsageReconcile) {
		t.Fatal("provider without meter should not advertise CapUsageReconcile")
	}
}

func TestReconcileUsageIntegerBoundary(t *testing.T) {
	boundary := math.Exp2(63) / float64(billing.SecondsPerGBHour)
	for _, tc := range []struct {
		name    string
		total   float64
		wantErr bool
	}{
		{"int64 boundary", boundary, true},
		{"above boundary", math.Nextafter(boundary, math.Inf(1)), true},
		{"below boundary", math.Nextafter(boundary, 0), false},
		{"huge finite total", math.MaxFloat64, true},
		{"negative", -1, true},
		{"zero", 0, false},
		{"fractional", 1.5, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]float64{"total": tc.total})
			}))
			defer server.Close()
			cfg := testConfig(server.URL)
			cfg.MeterID = "meter-1"
			p, err := NewProvider(cfg, nil)
			if err != nil {
				t.Fatal(err)
			}
			start := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
			got, err := p.ReconcileUsage(context.Background(), state.Account{ID: "acct-1"}, start, start.Add(time.Hour))
			if (err != nil) != tc.wantErr {
				t.Fatalf("ReconcileUsage = (%d, %v), want error=%v", got, err, tc.wantErr)
			}
			if !tc.wantErr {
				want := int64(math.Round(tc.total * float64(billing.SecondsPerGBHour)))
				if got != want || got < 0 {
					t.Errorf("ReconcileUsage = %d, want %d", got, want)
				}
			}
		})
	}
}

func TestPushUsageRecordUsesGBRamHoursAndDedupe(t *testing.T) {
	var calls int
	var received usageEvent
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/events/ingest" {
			http.NotFound(w, r)
			return
		}
		calls++
		var body ingestRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		received = body.Events[0]
		_, _ = io.WriteString(w, `{"inserted":1,"duplicates":0}`)
	}))
	defer server.Close()
	dedupe := &fakeUsageDedupe{seen: map[string]bool{}}
	p, err := NewProviderWithDedupe(testConfig(server.URL), nil, dedupe)
	if err != nil {
		t.Fatal(err)
	}
	sentAt := time.Date(2026, 8, 31, 8, 3, 27, 500, time.UTC)
	p.now = func() time.Time { return sentAt }
	hour := time.Date(2026, 8, 31, 10, 37, 0, 0, time.FixedZone("TRT", 3*60*60))
	acct := state.Account{ID: "acct-1", ProviderCustomerID: "customer-1"}
	mbSeconds := int64(1024 * 3600)
	if err := p.PushUsageRecord(context.Background(), acct, hour, mbSeconds); err != nil {
		t.Fatal(err)
	}
	if err := p.PushUsageRecord(context.Background(), acct, hour.Add(12*time.Minute), mbSeconds); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("Polar ingest calls = %d, want 1 after hourly dedupe", calls)
	}
	if got := received.Metadata["gb_ram_hours"].(float64); got != 1 {
		t.Errorf("gb_ram_hours = %v, want 1", got)
	}
	if got := received.Metadata["mb_seconds"].(float64); got != float64(mbSeconds) {
		t.Errorf("mb_seconds = %v, want %d", got, mbSeconds)
	}
	if received.ExternalID != "faas-usage-acct-1-2026-08-31T07:00:00Z" {
		t.Errorf("external_id = %q, want stable hourly id", received.ExternalID)
	}
	// ADR-20261028101500: a Polar meter counts events stamped after its last
	// reset, so the event is stamped when sent; the window stays in metadata.
	if received.Timestamp != "2026-08-31T08:03:27Z" {
		t.Errorf("timestamp = %q, want the delivery time", received.Timestamp)
	}
	if got := received.Metadata["window_start"]; got != "2026-08-31T07:00:00Z" {
		t.Errorf("window_start = %v, want the usage hour", got)
	}
}

func TestRequestInvoicePDF(t *testing.T) {
	var gotPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.Method + " " + r.URL.Path
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()
	p, err := NewProvider(testConfig(server.URL), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.RequestInvoicePDF(context.Background(), "order-1"); err != nil {
		t.Fatalf("RequestInvoicePDF: %v", err)
	}
	if gotPath != "POST /v1/orders/order-1/invoice" {
		t.Fatalf("request path = %q", gotPath)
	}
}

func TestVerifyWebhookNormalizesSubscriptionAndScheduledCancel(t *testing.T) {
	p, err := NewProvider(testConfig("http://example.test"), nil)
	if err != nil {
		t.Fatal(err)
	}
	when := time.Now().UTC()
	body := []byte(`{"type":"subscription.updated","data":{"id":"sub-1","customer_id":"customer-1","product_id":"hobby-product","status":"active"}}`)
	id := "msg-1"
	headers := map[string]string{
		"Webhook-Id":        id,
		"Webhook-Timestamp": strconv.FormatInt(when.Unix(), 10),
		"Webhook-Signature": SignForTest(body, "webhook-secret", id, when),
	}
	ev, err := p.VerifyWebhook(body, headers, 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if ev.Type != billing.EventSubscriptionUpdated || ev.CustomerID != "customer-1" || ev.SubscriptionID != "sub-1" || ev.PlanID != string(api.PlanHobby) {
		t.Fatalf("normalized event = %+v", ev)
	}

	cancelBody := []byte(`{"type":"subscription.canceled","data":{"id":"sub-1","customer_id":"customer-1","product_id":"hobby-product","status":"active","cancel_at_period_end":true}}`)
	cancelHeaders := map[string]string{
		"webhook-id":        "msg-2",
		"webhook-timestamp": strconv.FormatInt(when.Unix(), 10),
		"webhook-signature": SignForTest(cancelBody, "webhook-secret", "msg-2", when),
	}
	cancelEvent, err := p.VerifyWebhook(cancelBody, cancelHeaders, 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if cancelEvent.Type != billing.EventSubscriptionUpdated {
		t.Fatalf("scheduled cancellation mapped to %v, want subscription_updated", cancelEvent.Type)
	}
}

func TestCustomerSubscriptionsListsEveryStatus(t *testing.T) {
	var query url.Values
	maxPage := 1
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/subscriptions/" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		query = r.URL.Query()
		_, _ = io.WriteString(w, `{"items":[`+
			`{"id":"sub-2","status":"past_due","product_id":"scale-product"},`+
			`{"id":"sub-1","status":"canceled","product_id":"unknown-product"}],`+
			`"pagination":{"total_count":2,"max_page":`+strconv.Itoa(maxPage)+`}}`)
	}))
	defer srv.Close()
	p, err := NewProvider(testConfig(srv.URL), nil)
	if err != nil {
		t.Fatal(err)
	}
	subs, err := p.CustomerSubscriptions(t.Context(), "customer-1")
	if err != nil {
		t.Fatal(err)
	}
	// Polar's active filter leaves out past_due subscriptions.
	if query.Get("customer_id") != "customer-1" || query.Has("active") || query.Get("sorting") != "-started_at" {
		t.Fatalf("query = %v, want the customer's unfiltered listing, newest first", query)
	}
	want := []billing.Subscription{
		{ID: "sub-2", SubscriptionState: billing.SubscriptionState{Status: billing.SubscriptionStatusPastDue, PlanID: string(api.PlanScale)}},
		{ID: "sub-1", SubscriptionState: billing.SubscriptionState{Status: "canceled"}},
	}
	if !reflect.DeepEqual(subs, want) {
		t.Fatalf("subscriptions = %+v, want %+v", subs, want)
	}
	maxPage = 2
	if _, err := p.CustomerSubscriptions(t.Context(), "customer-1"); err == nil {
		t.Fatal("a partial listing was reported as complete")
	}
}

// subscription.cycled opens a period whose renewal order may still fail, so
// it must never end dunning the way a payment does.
func TestVerifyWebhookCycledIsNotAPayment(t *testing.T) {
	p, err := NewProvider(testConfig("http://example.test"), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		status string
		want   billing.EventType
	}{
		{status: "active", want: billing.EventSubscriptionUpdated},
		{status: "past_due", want: billing.EventUnknown},
	} {
		t.Run(tc.status, func(t *testing.T) {
			when := time.Now().UTC()
			body := []byte(`{"type":"subscription.cycled","data":{"id":"sub-1","customer_id":"customer-1","product_id":"pro-product","status":"` + tc.status + `"}}`)
			id := "cycled-" + tc.status
			ev, err := p.VerifyWebhook(body, map[string]string{
				"webhook-id":        id,
				"webhook-timestamp": strconv.FormatInt(when.Unix(), 10),
				"webhook-signature": SignForTest(body, "webhook-secret", id, when),
			}, 5*time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			if ev.Type != tc.want {
				t.Fatalf("subscription.cycled (%s) mapped to %v, want %v", tc.status, ev.Type, tc.want)
			}
		})
	}
}

func TestVerifyWebhookDoesNotActivateIncompleteSubscription(t *testing.T) {
	p, err := NewProvider(testConfig("http://example.test"), nil)
	if err != nil {
		t.Fatal(err)
	}
	when := time.Now().UTC()
	body := []byte(`{"type":"subscription.created","data":{"id":"sub-pending","customer_id":"customer-1","product_id":"hobby-product","status":"incomplete"}}`)
	headers := map[string]string{
		"webhook-id":        "pending-1",
		"webhook-timestamp": strconv.FormatInt(when.Unix(), 10),
		"webhook-signature": SignForTest(body, "webhook-secret", "pending-1", when),
	}
	ev, err := p.VerifyWebhook(body, headers, 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if ev.Type != billing.EventUnknown {
		t.Fatalf("incomplete subscription event = %v, want unknown", ev.Type)
	}
	if ev.PlanID != string(api.PlanHobby) || ev.SubscriptionID != "sub-pending" {
		t.Fatalf("incomplete event lost provider identifiers: %+v", ev)
	}
}

func TestVerifyWebhookActivatesActiveCreatedSubscription(t *testing.T) {
	p, err := NewProvider(testConfig("http://example.test"), nil)
	if err != nil {
		t.Fatal(err)
	}
	when := time.Now().UTC()
	body := []byte(`{"type":"subscription.created","data":{"id":"sub-active","customer_id":"customer-1","product_id":"hobby-product","status":"active"}}`)
	headers := map[string]string{
		"webhook-id":        "active-1",
		"webhook-timestamp": strconv.FormatInt(when.Unix(), 10),
		"webhook-signature": SignForTest(body, "webhook-secret", "active-1", when),
	}
	ev, err := p.VerifyWebhook(body, headers, 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if ev.Type != billing.EventPaymentSucceeded {
		t.Fatalf("active subscription event = %v, want payment_succeeded", ev.Type)
	}
}

func TestVerifyWebhookRejectsTampering(t *testing.T) {
	p, err := NewProvider(testConfig("http://example.test"), nil)
	if err != nil {
		t.Fatal(err)
	}
	when := time.Now().UTC()
	body := []byte(`{"type":"order.paid","data":{"id":"order-1","customer_id":"customer-1"}}`)
	headers := map[string]string{
		"webhook-id":        "msg-1",
		"webhook-timestamp": strconv.FormatInt(when.Unix(), 10),
		"webhook-signature": SignForTest(body, "wrong-secret", "msg-1", when),
	}
	if _, err := p.VerifyWebhook(body, headers, 5*time.Minute); err == nil || !errors.Is(err, billing.ErrBadSignature) {
		t.Fatalf("VerifyWebhook error = %v, want ErrBadSignature", err)
	}
}

func TestCancelAndRefund(t *testing.T) {
	var paths []string
	var refundIdempotencyKey string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		if r.URL.Path == "/v1/subscriptions/sub-1" {
			_, _ = io.WriteString(w, `{"id":"sub-1","current_period_end":"2026-09-30T00:00:00Z","cancel_at_period_end":true}`)
			return
		}
		if r.URL.Path == "/v1/orders/order-1" {
			_, _ = io.WriteString(w, `{"id":"order-1"}`)
			return
		}
		if r.URL.Path == "/v1/refunds" {
			if r.Method == http.MethodGet {
				_, _ = io.WriteString(w, `{"items":[],"pagination":{"total_count":0,"max_page":1}}`)
				return
			}
			if h := r.Header.Get("Idempotency-Key"); h != "" {
				t.Errorf("refund POST must not carry Idempotency-Key (stdlib replays it), got %q", h)
			}
			var body struct {
				Metadata map[string]string `json:"metadata"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			refundIdempotencyKey = body.Metadata[refundMetadataKey]
			_, _ = io.WriteString(w, `{"id":"refund-1","amount":500,"currency":"usd"}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	p, err := NewProvider(testConfig(server.URL), nil)
	if err != nil {
		t.Fatal(err)
	}
	effective, err := p.CancelAtPeriodEnd(context.Background(), state.Account{ID: "acct-1", StripeSubscriptionItem: "sub-1"})
	if err != nil || effective.IsZero() {
		t.Fatalf("CancelAtPeriodEnd = %v, %v", effective, err)
	}
	refund, err := p.Refund(context.Background(), "order-1", 500)
	if err != nil || refund.ProviderRefundID != "refund-1" || refund.ChargeID != "order-1" {
		t.Fatalf("Refund = %+v, %v", refund, err)
	}
	if refundIdempotencyKey != "faas-refund-order-1-500" {
		t.Fatalf("refund metadata idempotency key = %q", refundIdempotencyKey)
	}
	// PATCH subscription, then the refund preflight listing, the order read
	// (its net/tax split), then the single refund POST — Polar ignores
	// Idempotency-Key, so Refund reads the order's refunds before writing.
	if len(paths) != 4 || paths[1] != "GET /v1/refunds" || paths[2] != "GET /v1/orders/order-1" || paths[3] != "POST /v1/refunds" {
		t.Fatalf("API paths = %v", paths)
	}
}

func TestRefundUsesContextIdempotencyKey(t *testing.T) {
	var got string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/orders/order-1" {
			_, _ = io.WriteString(w, `{"id":"order-1"}`)
			return
		}
		if r.URL.Path != "/v1/refunds" {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, `{"items":[],"pagination":{"total_count":0,"max_page":1}}`)
			return
		}
		var body struct {
			Metadata map[string]string `json:"metadata"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		got = body.Metadata[refundMetadataKey]
		_, _ = io.WriteString(w, `{"id":"refund-operator","amount":250,"currency":"usd","status":"pending"}`)
	}))
	defer server.Close()
	p, err := NewProvider(testConfig(server.URL), nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := billing.ContextWithIdempotencyKey(context.Background(), "operator-refund-42")
	if _, err := p.Refund(ctx, "order-1", 250); err != nil {
		t.Fatalf("Refund: %v", err)
	}
	if got != "operator-refund-42" {
		t.Fatalf("refund metadata idempotency key = %q, want operator-refund-42", got)
	}
}
