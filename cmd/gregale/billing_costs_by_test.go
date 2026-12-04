package main_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
)

// TestBillingCostsBy pins ADR-20261203075738: --by sends the grouping to the
// organization route and prints one row per group with its share; an unknown
// grouping fails before any request.
func TestBillingCostsBy(t *testing.T) {
	main.ResetJSONOut(t)
	body := `{"period_start":"2026-12-01T00:00:00Z","period_end":"2027-01-01T00:00:00Z","as_of":"2026-12-03T10:00:00Z","known_usage_millicents":4000,"meters":[{"meter":"compute","coverage":{"complete":true}}],
		"breakdown":{"by":"deployer","groups":[
			{"id":"u-1","name":"alice@example.com","kind":"member","net_millicents":3000},
			{"name":"github","kind":"automation","net_millicents":1000}]}}`
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/orgs/acme/billing/costs" {
			http.NotFound(w, r)
			return
		}
		gotQuery = r.URL.Query().Get("by")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	out, restore := main.CaptureStdout(t)
	code := main.Run([]string{"billing", "costs", "--org", "acme", "--by", "deployer"})
	restore()
	got := out.String()
	if code != 0 || gotQuery != "deployer" {
		t.Fatalf("exit %d, by=%q:\n%s", code, gotQuery, got)
	}
	for _, want := range []string{"DEPLOYER", "alice@example.com", "75%", "(github deploys)", "25%"} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q:\n%s", want, got)
		}
	}
	gotQuery = ""
	if code := main.Run([]string{"billing", "costs", "--org", "acme", "--by", "app"}); code == 0 || gotQuery != "" {
		t.Errorf("--by app: exit %d, request by=%q; want a failure before any request", code, gotQuery)
	}
}
