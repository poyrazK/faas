package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestPostgresPromotionAlertPreviewCommand(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != http.MethodGet || r.URL.Path != "/v1/orgs/acme/projects/shop/environments/production/postgres-query-capture/preview" ||
			q.Get("since") != "7d" || q.Get("min_slowdown_percent") != "40" || q.Has("min_added_ms_per_minute") {
			t.Errorf("unexpected preview request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(api.PostgresPromotionQueryAlertPreview{
			BaselineSource: "saved_policy", Counts: api.PostgresPromotionQueryAlertPreviewCounts{Evaluated: 1, NoLongerEligible: 1},
			Items: []api.PostgresPromotionQueryAlertPreviewItem{
				{PromotionID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", BaselineVerdict: "eligible",
					ProposedVerdict: "below_threshold", Change: "no_longer_eligible"},
			},
		})
	}))
	t.Cleanup(server.Close)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var out bytes.Buffer
	previous := osStdout
	osStdout = &out
	t.Cleanup(func() { osStdout = previous })
	code := run([]string{"--org", "acme", "--json", "postgres", "promotion-capture", "preview", "--project",
		"shop", "--scope", "production", "--since", "7d", "--min-slowdown-percent", "40"})
	var report api.PostgresPromotionQueryAlertPreview
	if err := json.Unmarshal(out.Bytes(), &report); code != 0 || err != nil ||
		report.Counts.NoLongerEligible != 1 || len(report.Items) != 1 || report.Items[0].ProposedVerdict != "below_threshold" {
		t.Fatalf("preview exit %d, response %s: %v", code, out.String(), err)
	}
}
