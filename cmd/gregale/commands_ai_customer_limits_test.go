package main_test

// adr: 20261212122309 — `gregale ai customer-limits` merges --set values
// onto a customer's current own limits (a PUT replaces both kinds),
// removes with --remove, lists the result, and refuses a malformed --set
// without writing.

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
)

func TestCmdAICustomerLimits(t *testing.T) {
	var writes []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const base = "/v1/outbound/integrations/int-1/ai-customer-limits"
		switch {
		case r.Method == http.MethodGet && r.URL.Path == base:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"customer_daily_token_limit":500,"customer_daily_cost_limit_millicents":null,"limits":[` +
				`{"platform_tenant_id":"11111111-1111-4111-8111-111111111111","external_ref":"acme","name":"Acme",` +
				`"daily_token_limit":null,"daily_cost_limit_millicents":2000000,"updated_at":"2026-12-13T00:00:00Z"}]}`))
		case strings.HasPrefix(r.URL.Path, base+"/") && (r.Method == http.MethodPut || r.Method == http.MethodDelete):
			body, _ := io.ReadAll(r.Body)
			writes = append(writes, r.Method+" "+strings.TrimPrefix(r.URL.EscapedPath(), base+"/")+" "+strings.TrimSpace(string(body)))
			if r.Method == http.MethodPut {
				_ = json.NewEncoder(w).Encode(map[string]any{})
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	var buf bytes.Buffer
	prev := (*main.OsStdout)
	(*main.OsStdout) = &buf
	defer func() { (*main.OsStdout) = prev }()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	if code := main.CmdAI([]string{"customer-limits", "int-1", "--set", "ref:acme:tokens=2000000", "--remove", "ref:old"}); code != 0 {
		t.Fatalf("customer-limits exit = %d", code)
	}
	// acme keeps its $20 cost limit while gaining a token limit.
	want := []string{`PUT ref:acme {"daily_token_limit":2000000,"daily_cost_limit_millicents":2000000}`, "DELETE ref:old "}
	if strings.Join(writes, "|") != strings.Join(want, "|") {
		t.Fatalf("writes = %q", writes)
	}
	if out := buf.String(); !strings.Contains(out, "Every customer: 500 tokens") || !strings.Contains(out, "Acme") {
		t.Fatalf("output = %q", out)
	}
	for _, bad := range []string{"acme:tokens=5", "ref:acme:pounds=5", "ref:acme:tokens=0", "ref:acme"} {
		if code := main.CmdAI([]string{"customer-limits", "int-1", "--set", bad}); code == 0 {
			t.Errorf("--set %q exit 0", bad)
		}
	}
	if len(writes) != 2 {
		t.Fatalf("a malformed --set wrote: %q", writes)
	}
}
