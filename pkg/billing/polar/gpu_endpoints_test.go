package polar

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/billing"
)

func gpuEndpointTestConfig(baseURL string) Config {
	cfg := testConfig(baseURL)
	cfg.GPUEndpointBillingMode = GPUEndpointBillingLive
	cfg.GPUEndpointBillingFrom = "2027-01-01T00:00:00Z"
	cfg.GPUEndpointMeterID = "meter-gpu"
	return cfg
}

func TestGPUEndpointBillingDefaultsOffAndValidatesItsConfig(t *testing.T) {
	p, err := NewProvider(testConfig("http://example.test"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, live := p.GPUEndpointBillingFrom(); live {
		t.Fatal("the default provider charges GPU endpoints")
	}
	if err := p.PublishGPUEndpointCharge(context.Background(), billing.GPUEndpointCharge{}); err == nil {
		t.Fatal("a provider that is off published a charge")
	}
	for name, edit := range map[string]func(*Config){
		"mid-month start":      func(c *Config) { c.GPUEndpointBillingFrom = "2027-01-02T00:00:00Z" },
		"no start":             func(c *Config) { c.GPUEndpointBillingFrom = "" },
		"no meter":             func(c *Config) { c.GPUEndpointMeterID = "" },
		"compute meter reused": func(c *Config) { c.GPUEndpointMeterID = c.MeterID },
		"event reused":         func(c *Config) { c.GPUEndpointUsageEventName = c.UsageEventName },
		"unknown mode":         func(c *Config) { c.GPUEndpointBillingMode = "shadow" },
	} {
		cfg := gpuEndpointTestConfig("http://example.test")
		edit(&cfg)
		if _, err := NewProvider(cfg, nil); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestPublishGPUEndpointChargeSendsTheDifference(t *testing.T) {
	var got usageEvent
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body ingestRequest
		if r.URL.Path != "/v1/events/ingest" || json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Events) != 1 {
			http.Error(w, "bad event", http.StatusBadRequest)
			return
		}
		got = body.Events[0]
		_ = json.NewEncoder(w).Encode(ingestResponse{Inserted: 1})
	}))
	defer server.Close()
	p, err := NewProvider(gpuEndpointTestConfig(server.URL), nil)
	if err != nil {
		t.Fatal(err)
	}
	month := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	charge := billing.GPUEndpointCharge{ID: "step-1", AccountID: "acct", Month: month, At: month.Add(time.Hour), DeliveredMillicents: 100, TargetMillicents: 350}
	if err := p.PublishGPUEndpointCharge(context.Background(), charge); err != nil {
		t.Fatal(err)
	}
	if got.ExternalID != "step-1" || got.ExternalCustomerID != "acct" || got.Metadata["charge_millicents"] != float64(250) {
		t.Fatalf("event = %+v", got)
	}
	charge.Month = month.AddDate(0, -1, 0)
	if err := p.PublishGPUEndpointCharge(context.Background(), charge); err == nil {
		t.Fatal("charged a month before billing began")
	}
}
