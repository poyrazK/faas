package main_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestGregaleModelsCommands(t *testing.T) {
	var calls []string
	var packs []int64
	var secrets []api.AppSecretResponse
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodGet {
			calls = append(calls, r.Method+" "+r.URL.Path)
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/outbound/gregale-models/connection":
			_ = json.NewEncoder(w).Encode(api.GregaleAIConnection{IntegrationID: "int-g"})
		case "GET /v1/outbound/integrations":
			_ = json.NewEncoder(w).Encode(api.OutboundIntegrationOfferList{Items: []api.OutboundIntegrationOffer{{ID: "int-g", Name: "gregale", AIProvider: "openai", CredentialConfigured: true}}})
		case "PUT /v1/apps/shop/outbound-bindings/int-g":
			_ = json.NewEncoder(w).Encode(api.OutboundAppBinding{})
		case "GET /v1/apps/shop/secrets":
			_ = json.NewEncoder(w).Encode(api.AppSecretListResponse{Secrets: secrets})
		case "GET /v1/outbound/gregale-models":
			_ = json.NewEncoder(w).Encode(api.GregaleAIModelList{Items: []api.GregaleAIModel{{Name: "open-chat", Kind: "chat", InputMillicentsPerMTok: 60_000}}})
		case "GET /v1/outbound/gregale-models/credit":
			_ = json.NewEncoder(w).Encode(api.GregaleAICredit{AIModelBalance: api.AIModelBalance{CreditMillicents: 500_000, AvailableMillicents: 500_000}, PackCents: []int64{1000, 2550}})
		case "POST /v1/outbound/gregale-models/credit/checkouts":
			var req api.BuyGregaleAICreditRequest
			_ = json.Unmarshal(raw, &req)
			packs = append(packs, req.PackCents)
			_ = json.NewEncoder(w).Encode(api.GregaleAICreditCheckout{CheckoutURL: "https://pay.test/1"})
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	t.Setenv("HOME", t.TempDir())
	run := func(args ...string) (int, string) {
		stdout, restore := main.CaptureStdout(t)
		defer restore()
		code := main.Run(args)
		return code, stdout.String()
	}
	if code, out := run("add", "ai", "--app", "shop", "--provider", "gregale"); code != 0 || !strings.Contains(out, "OPENAI_BASE_URL") {
		t.Fatalf("add ai = %d %s", code, out)
	}
	secrets = []api.AppSecretResponse{{Key: "OPENAI_API_KEY"}}
	if code, out := run("add", "ai", "--app", "shop", "--provider", "gregale"); code != 0 || strings.Contains(out, "Set OPENAI_") || !strings.Contains(out, "Set GREGALE_AI_GREGALE_BASE_URL=") || !strings.Contains(out, "Kept the app's OPENAI_ settings") {
		t.Fatalf("add ai beside OpenAI = %d %s", code, out)
	}
	if calls[0] != "POST /v1/outbound/gregale-models/connection" || slices.Contains(calls, "POST /v1/outbound/integrations") || slices.ContainsFunc(calls, func(c string) bool { return strings.HasSuffix(c, "/credential") }) {
		t.Fatalf("calls = %v", calls)
	}
	if code, _ := run("add", "ai", "--app", "shop", "--provider", "gregale", "--key-env", "OPENAI_API_KEY"); code == 0 {
		t.Fatal("a provider key was accepted for Gregale models")
	}
	if code, out := run("ai", "models"); code != 0 || !strings.Contains(out, "open-chat") {
		t.Fatalf("ai models = %d %s", code, out)
	}
	if code, out := run("ai", "credit"); code != 0 || !strings.Contains(out, "<10|25.50>") {
		t.Fatalf("ai credit = %d %s", code, out)
	}
	if code, out := run("ai", "credit", "buy", "--amount", "10"); code != 0 || !strings.Contains(out, "https://pay.test/1") || !slices.Equal(packs, []int64{1000}) {
		t.Fatalf("buy = %d %s %v", code, out, packs)
	}
	if code, out := run("ai", "credit", "--amount", "10"); code != 0 || !strings.Contains(out, "https://pay.test/1") || !slices.Equal(packs, []int64{1000, 1000}) {
		t.Fatalf("ai credit --amount = %d %s, packs %v", code, out, packs)
	}
	if code, _ := run("ai", "credit", "buy", "--amount", "0.001"); code == 0 || len(packs) != 2 {
		t.Fatal("a fraction of a cent started a checkout")
	}
}
