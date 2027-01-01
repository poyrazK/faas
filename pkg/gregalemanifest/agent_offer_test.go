package gregalemanifest

// adr: 20261222164500 — amendment 9: gregale.yaml sets an agent's offer.

import (
	"encoding/json"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/onebox-faas/faas/pkg/api"
)

func offerConfig(t *testing.T, text string) (AgentOfferConfig, error) {
	t.Helper()
	var o AgentOfferConfig
	dec := yaml.NewDecoder(strings.NewReader(text))
	dec.KnownFields(true)
	return o, dec.Decode(&o)
}

func TestAgentOfferRequest(t *testing.T) {
	o, err := offerConfig(t, `
title: Invoice triage
price_usd: 0.50
customer_start: true
trial_runs: 3
files: required
chat: true
chat_pricing: conversation
chat_messages_max: 20
input_schema:
  type: object
  properties:
    zebra: {type: string}
    apple: {type: integer, maximum: 5}
connections:
  - provider: google
    scopes: [a, b]
`)
	if err != nil {
		t.Fatal(err)
	}
	got, err := o.Request()
	if err != nil {
		t.Fatal(err)
	}
	if *got.Pricing.PriceMillicents != 50_000 || got.Pricing.Model != api.AgentPricingPerRun || !got.CustomerStart || got.TrialRuns != 3 ||
		got.Files != api.AgentOfferFilesRequired || !got.Chat ||
		got.ChatPricing != api.AgentChatPerConversation || got.ChatMessagesMax != 20 || len(got.Connections) != 1 {
		t.Errorf("request = %+v", got)
	}
	// The form shows the properties in this order.
	const schema = `{"type":"object","properties":{"zebra":{"type":"string"},"apple":{"type":"integer","maximum":5}}}`
	if string(got.InputSchema) != schema {
		t.Errorf("input_schema = %s", got.InputSchema)
	}
	out, err := yaml.Marshal(o)
	if err != nil {
		t.Fatal(err)
	}
	back, err := offerConfig(t, string(out))
	if err != nil || string(back.InputSchema) != schema {
		t.Errorf("round trip = %s, %v from\n%s", back.InputSchema, err, out)
	}
}

func TestAgentOfferUsagePricing(t *testing.T) {
	o, err := offerConfig(t, "title: A\nusage: {ai_markup_percent: 12.5, compute_usd_per_gb_hour: 0.2, charge_failed_runs: false}\n")
	if err != nil {
		t.Fatal(err)
	}
	got, err := o.Request()
	if err != nil || *got.Pricing.AIMarkupBasisPoints != 1250 || *got.Pricing.ComputeMillicentsPerGBHour != 20_000 || *got.Pricing.ChargeFailedRuns {
		t.Errorf("request = %+v, %v", got.Pricing, err)
	}
}

func TestAgentOfferFailedCheckPricing(t *testing.T) {
	for name, tc := range map[string]struct{ text, want string }{
		"free with a price": {"title: A\nprice_usd: 5\n", `{"model":"per_run","price_millicents":500000}`},
		"charged with a price": {"title: A\nprice_usd: 5\nfailed_checks: {ai_markup_percent: 20, compute_usd_per_gb_hour: 0.1}\n",
			`{"model":"per_run","price_millicents":500000,"ai_markup_basis_points":2000,"compute_millicents_per_gb_hour":10000,"charge_failed_checks":true}`},
		"free with usage": {"title: A\nusage: {ai_markup_percent: 0, compute_usd_per_gb_hour: 0, charge_failed_runs: true, charge_failed_checks: false}\n",
			`{"model":"usage","ai_markup_basis_points":0,"compute_millicents_per_gb_hour":0,"charge_failed_runs":true,"charge_failed_checks":false}`},
	} {
		o, err := offerConfig(t, tc.text)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		request, err := o.Request()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got, err := json.Marshal(request.Pricing); err != nil || string(got) != tc.want {
			t.Errorf("%s: %s, %v; want %s", name, got, err, tc.want)
		}
	}
}

func TestAgentOfferSchemaKeepsDates(t *testing.T) {
	o, err := offerConfig(t, "title: A\nprice_usd: 1\ninput_schema: {enum: [2026-01-01, \"2026-04-01\", 2026-01-01T10:00:00Z]}\n")
	if err != nil || string(o.InputSchema) != `{"enum":["2026-01-01","2026-04-01","2026-01-01T10:00:00Z"]}` {
		t.Errorf("schema = %s, %v", o.InputSchema, err)
	}
}

func TestAgentOfferRefusals(t *testing.T) {
	for name, text := range map[string]string{
		"no price":        "title: A\n",
		"both prices":     "title: A\nprice_usd: 1\nusage: {compute_usd_per_gb_hour: 1}\n",
		"checks twice":    "title: A\nusage: {compute_usd_per_gb_hour: 1}\nfailed_checks: {compute_usd_per_gb_hour: 1}\n",
		"checks unpriced": "title: A\nprice_usd: 1\nfailed_checks: {ai_markup_percent: 5}\n",
		"negative":        "title: A\nprice_usd: -1\n",
		"fine fraction":   "title: A\nprice_usd: 0.000001\n",
		"exponent":        "title: A\nprice_usd: 1e3\n",
		"unknown field":   "title: A\nprice_usd: 1\nprice: 1\n",
		"schema twice":    "title: A\nprice_usd: 1\ninput_schema: {a: 1, a: 2}\n",
		"schema merge":    "title: A\nprice_usd: 1\ninput_schema: {<<: {a: 1}}\n",
		"schema bomb":     "title: A\nprice_usd: 1\ninput_schema: {a: &a [xxxxxxxxxx,xxxxxxxxxx,xxxxxxxxxx,xxxxxxxxxx], b: &b [*a,*a,*a,*a,*a,*a,*a,*a,*a,*a], c: &c [*b,*b,*b,*b,*b,*b,*b,*b,*b,*b], d: &d [*c,*c,*c,*c,*c,*c,*c,*c,*c,*c], e: [*d,*d,*d,*d,*d,*d,*d,*d,*d,*d]}\n",
		"schema circular": "title: A\nprice_usd: 1\ninput_schema: &a {a: *a}\n",
	} {
		o, err := offerConfig(t, text)
		if err == nil {
			_, err = o.Request()
		}
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
