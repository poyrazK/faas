package main_test

// adr: 20261212122309 — `gregale ai customers` reads one day of AI usage by
// customer, passes the customer filter through, and refuses a malformed one
// without calling the API.

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
)

func TestCmdAICustomers(t *testing.T) {
	var query string
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/v1/outbound/integrations/int-1/ai-usage/customers" {
			http.NotFound(w, r)
			return
		}
		query = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"usage_date":"2026-12-12","tracked_customers":2,"items":[` +
			`{"platform_tenant_id":"11111111-1111-4111-8111-111111111111","external_ref":"acme","name":"Acme","requests":3,` +
			`"error_requests":0,"input_tokens":65,"output_tokens":30,"cached_input_tokens":0,"cache_write_tokens":0,"tokens":95,"cost_millicents":1100},` +
			`{"platform_tenant_id":"22222222-2222-4222-8222-222222222222","external_ref":"","name":"","requests":1,` +
			`"error_requests":1,"input_tokens":1,"output_tokens":0,"cached_input_tokens":0,"cache_write_tokens":0,"tokens":1,"cost_millicents":0}]}`))
	}))
	defer srv.Close()
	var buf bytes.Buffer
	prev := (*main.OsStdout)
	(*main.OsStdout) = &buf
	defer func() { (*main.OsStdout) = prev }()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	if code := main.CmdAI([]string{"customers", "int-1", "--customer", "ref:acme", "--limit", "5"}); code != 0 {
		t.Fatalf("customers exit = %d", code)
	}
	out := buf.String()
	if query != "customer=ref%3Aacme&limit=5" || !strings.Contains(out, "Customers: 2") || !strings.Contains(out, "acme") ||
		!strings.Contains(out, "(deleted)") {
		t.Fatalf("customers output %q, query %q", out, query)
	}
	if code := main.CmdAI([]string{"customers", "int-1", "--customer", "acme"}); code == 0 || calls != 1 {
		t.Fatalf("a malformed customer = exit %d, %d API calls", code, calls)
	}
}
