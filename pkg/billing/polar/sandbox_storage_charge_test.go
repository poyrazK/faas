// adr: 20261122132055 §8 amendment 2 — paused sandbox storage charges reach
// Polar as idempotent events on their own charge meter, off by default.
package polar

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/billing"
)

func sandboxStorageTestConfig(baseURL, mode string) Config {
	cfg := testConfig(baseURL)
	cfg.SandboxStorageBillingMode = mode
	cfg.SandboxStorageBillingFrom = "2026-12-01T00:00:00Z"
	cfg.SandboxStorageUsageEventName = "sandbox_storage_usage"
	cfg.SandboxStorageMeterID = "meter-sandbox-storage"
	return cfg
}

func TestSandboxStorageBillingDefaultsOffAndValidatesItsConfig(t *testing.T) {
	p, err := NewProvider(testConfig("http://example.test"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := p.SandboxStorageLineItemPolicy(); ok || p.Capabilities().Has(billing.CapSandboxStorageUsage) {
		t.Fatal("the default provider charges sandbox storage")
	}
	for name, edit := range map[string]func(*Config){
		"mid-month activation":        func(c *Config) { c.SandboxStorageBillingFrom = "2026-12-02T00:00:00Z" },
		"offset activation":           func(c *Config) { c.SandboxStorageBillingFrom = "2026-12-01T03:00:00+03:00" },
		"no meter":                    func(c *Config) { c.SandboxStorageMeterID = "" },
		"compute meter reused":        func(c *Config) { c.SandboxStorageMeterID = c.MeterID },
		"object storage meter reused": func(c *Config) { c.ObjectStorageMeterID, c.SandboxStorageMeterID = "m-obj", "m-obj" },
		"event reused":                func(c *Config) { c.SandboxStorageUsageEventName = c.UsageEventName },
		"unknown mode":                func(c *Config) { c.SandboxStorageBillingMode = "on" },
	} {
		cfg := sandboxStorageTestConfig("http://example.test", SandboxStorageBillingShadow)
		edit(&cfg)
		if _, err := NewProvider(cfg, nil); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	shadow, err := NewProvider(sandboxStorageTestConfig("http://example.test", SandboxStorageBillingShadow), nil)
	if err != nil {
		t.Fatal(err)
	}
	policy, ok := shadow.SandboxStorageLineItemPolicy()
	if !ok || policy.Mode != billing.MeterDeliveryShadow || policy.Provider != "polar" || !policy.Valid() ||
		!policy.EffectiveFrom.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("shadow policy = %+v, %v", policy, ok)
	}
	if shadow.Capabilities().Has(billing.CapSandboxStorageUsage) {
		t.Fatal("a shadow provider advertises live sandbox storage")
	}
	if err := shadow.PublishSandboxStorageCharge(context.Background(), billing.SandboxStorageChargeStep{AccountID: "acct",
		PeriodStart: policy.EffectiveFrom, At: time.Now(), TargetMillicents: 1}); err == nil {
		t.Fatal("a shadow provider published a charge")
	}
}

func TestPublishSandboxStorageChargeSendsTheStepDifference(t *testing.T) {
	var got []usageEvent
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body ingestRequest
		if r.URL.Path != "/v1/events/ingest" || json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Events) != 1 {
			http.Error(w, "bad event", http.StatusBadRequest)
			return
		}
		got = append(got, body.Events[0])
		_, _ = io.WriteString(w, `{"inserted":1,"duplicates":0}`)
	}))
	defer server.Close()
	p, err := NewProvider(sandboxStorageTestConfig(server.URL, SandboxStorageBillingLive), nil)
	if err != nil {
		t.Fatal(err)
	}
	if policy, ok := p.SandboxStorageLineItemPolicy(); !ok || policy.Mode != billing.MeterDeliveryLive || !p.Capabilities().Has(billing.CapSandboxStorageUsage) {
		t.Fatalf("live provider policy = %+v, %v", policy, ok)
	}
	period := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	at := period.Add(10 * 24 * time.Hour)
	for _, bad := range []billing.SandboxStorageChargeStep{
		{AccountID: "acct", PeriodStart: period, At: at, DeliveredMillicents: 500, TargetMillicents: 500},
		{AccountID: "acct", PeriodStart: period.Add(time.Hour), At: at, TargetMillicents: 1},
		{PeriodStart: period, At: at, TargetMillicents: 1},
		{AccountID: "acct", PeriodStart: period, At: at, TargetMillicents: 1, Record: &billing.SandboxStorageMonthRecord{StorageMillicents: -1}},
	} {
		if err := p.PublishSandboxStorageCharge(context.Background(), bad); err == nil {
			t.Fatalf("invalid step %+v was published", bad)
		}
	}
	if len(got) != 0 {
		t.Fatalf("invalid steps reached Polar: %+v", got)
	}
	if err := p.PublishSandboxStorageCharge(context.Background(), billing.SandboxStorageChargeStep{AccountID: "acct", PeriodStart: period,
		DeliveredMillicents: 30_000, TargetMillicents: 45_000, At: at,
		Record: &billing.SandboxStorageMonthRecord{StoredByteHours: 7, IncludedByteHours: 3, MillicentsPerGiBMonth: 3000, StorageMillicents: 60_000}}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("published %d events, want 1", len(got))
	}
	ev := got[0]
	if ev.Name != "sandbox_storage_usage" || ev.ExternalCustomerID != "acct" || ev.ExternalID != "faas-sandbox-storage-acct-2026-12-45000" {
		t.Fatalf("event = %+v", ev)
	}
	if ev.Metadata["charge_millicents"] != float64(15_000) || ev.Metadata["cumulative_millicents"] != float64(45_000) ||
		ev.Metadata["uncapped_millicents"] != float64(60_000) || ev.Metadata["stored_byte_hours"] != float64(7) {
		t.Fatalf("metadata = %+v", ev.Metadata)
	}
}
