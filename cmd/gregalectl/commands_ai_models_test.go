package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestAIModelsSupplierReadsTheKeyFromStdin(t *testing.T) {
	seen := operatorAPIServer(t, map[string]any{})
	_, stderr, restore := captureOperatorIO()
	defer restore()
	previous := operatorStdin
	operatorStdin = strings.NewReader("sk-secret\n")
	defer func() { operatorStdin = previous }()
	args := []string{"ai-models", "supplier", "--name", "host-a", "--origin", "https://api.host.test", "--resale-approval", "contract 1", "--daily-limit", "50", "--key-stdin", "--enabled"}
	if code := run(args); code != 0 {
		t.Fatalf("run = %d, stderr=%s", code, stderr.String())
	}
	got := (*seen)[0]
	if got.path != "/v1/admin/ai-models/suppliers/host-a" || got.body["api_key"] != "sk-secret" || got.body["daily_cost_limit_millicents"] != float64(5_000_000) {
		t.Fatalf("request = %+v", got)
	}
}

func TestAIModelsModelAndGrant(t *testing.T) {
	seen := operatorAPIServer(t, api.AIModelBalance{CreditMillicents: 500_000})
	out, stderr, restore := captureOperatorIO()
	defer restore()
	if code := run([]string{"ai-models", "model", "--name", "open-chat", "--supplier", "host-a", "--supplier-model", "vendor/chat", "--input", "0.6", "--output", "2.4", "--context", "128000", "--max-output", "16384", "--enabled"}); code != 0 {
		t.Fatalf("model = %d, stderr=%s", code, stderr.String())
	}
	if body := (*seen)[0].body; body["input_millicents_per_mtok"] != float64(60_000) || body["cached_input_millicents_per_mtok"] != float64(60_000) || body["output_millicents_per_mtok"] != float64(240_000) {
		t.Fatalf("model body = %v", body)
	}
	grant := []string{"ai-models", "grant", "--account-id", testAccountID, "--amount", "5", "--note", "pilot credit", "--yes"}
	if run(grant) != 0 || run(grant) != 0 {
		t.Fatalf("grant failed: %s", stderr.String())
	}
	first, retry := (*seen)[1], (*seen)[2]
	if first.body["amount_millicents"] != float64(500_000) || first.idempotency == "" || first.idempotency != retry.idempotency || !strings.Contains(out.String(), "credit=$5.00000") {
		t.Fatalf("grant = %+v, retry = %+v, out = %s", first, retry, out.String())
	}
	for _, bad := range [][]string{
		{"ai-models", "grant", "--account-id", testAccountID, "--amount", "-5", "--note", "pilot credit", "--yes"},
		{"ai-models", "grant", "--account-id", testAccountID, "--amount", "5", "--note", "pilot credit"},
		{"ai-models", "allowances", "--hobby", "1"},
	} {
		if run(bad) != 2 {
			t.Errorf("%v was accepted", bad)
		}
	}
	if len(*seen) != 3 {
		t.Fatalf("a refused command sent a request: %+v", *seen)
	}
}

func TestAIModelsRepeatedGrantSaysSo(t *testing.T) {
	operatorAPIServer(t, api.AIModelCreditGrant{AIModelBalance: api.AIModelBalance{CreditMillicents: 500_000}, AlreadyGranted: true})
	out, stderr, restore := captureOperatorIO()
	defer restore()
	if code := run([]string{"ai-models", "grant", "--account-id", testAccountID, "--amount", "5", "--note", "pilot credit", "--yes"}); code != 0 {
		t.Fatalf("grant = %d, stderr=%s", code, stderr.String())
	}
	if !strings.Contains(out.String(), "granted=0") || !strings.Contains(out.String(), "nothing was added") {
		t.Fatalf("out = %s", out.String())
	}
}

func TestAIModelsListJSON(t *testing.T) {
	seen := operatorAPIServer(t, api.AIModelCatalog{Suppliers: []api.AIModelSupplier{{Name: "host-a", KeyConfigured: true}}})
	out, stderr, restore := captureOperatorIO()
	defer restore()
	jsonOutput = true
	if code := run([]string{"ai-models", "list"}); code != 0 {
		t.Fatalf("run = %d, stderr=%s", code, stderr.String())
	}
	if path := (*seen)[0].path; path != "/v1/admin/ai-models" {
		t.Fatalf("path = %q", path)
	}
	var catalog api.AIModelCatalog
	if err := json.Unmarshal(out.Bytes(), &catalog); err != nil || len(catalog.Suppliers) != 1 || !catalog.Suppliers[0].KeyConfigured {
		t.Fatalf("json = %q, err = %v", out.String(), err)
	}
}
