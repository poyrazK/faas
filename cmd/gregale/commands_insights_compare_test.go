package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// ADR-20261225220000: `gregale insight saved compare` picks the app's latest
// deploy, prints the before-and-after funnel and saves it on request.
func TestInsightSavedCompare(t *testing.T) {
	at := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	changes := []api.DeploymentTrafficChange{{ID: "c2", App: "web", DeploymentID: "d2", Revision: 8, StartedAt: at},
		{ID: "c1", App: "web", DeploymentID: "d1", Revision: 7, StartedAt: at.AddDate(0, 0, -5)}}
	early, savedToken, asked := false, "", ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		base := "/v1/projects/shop/environments/production/insights"
		steps := func(first, last int64) []api.InsightFunnelStep {
			return []api.InsightFunnelStep{{Event: "cart", Units: first, ConversionFromFirst: 1}, {Event: "paid", Units: last, ConversionFromFirst: float64(last) / float64(first)}}
		}
		switch r.Method + " " + r.URL.Path {
		case "GET " + base + "/deployment-changes":
			asked = r.URL.RawQuery
			out := changes
			if r.URL.Query().Get("app") == "idle" {
				out = nil
			}
			_ = json.NewEncoder(w).Encode(api.DeploymentTrafficChangeList{Changes: out})
		case "GET " + base + "/saved/checkout/deployment-comparison/c2":
			if early {
				w.WriteHeader(http.StatusAccepted)
				_ = json.NewEncoder(w).Encode(api.FunnelReleaseComparisonPending{ReadyAt: at.AddDate(0, 0, 8)})
				return
			}
			out := api.FunnelDeploymentComparisonPreview{SaveToken: "token"}
			out.Change = changes[0]
			out.Comparison.Previous.Steps, out.Comparison.Current.Steps = steps(100, 40), steps(80, 24)
			out.OverlappingChanges = []api.DeploymentTrafficChange{{ID: "w", App: "worker", Revision: 3, StartedAt: at.Add(time.Hour)}}
			_ = json.NewEncoder(w).Encode(out)
		case "POST " + base + "/saved/checkout/deployment-comparison/c2":
			var req api.SaveFunnelReleaseComparisonRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			savedToken = req.SaveToken
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(api.AnalyticsReleaseReview{AnalyticsReleaseReviewSummary: api.AnalyticsReleaseReviewSummary{ID: "review-1"}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	run := func(args ...string) (int, string, string) {
		main.ResetJSONOut(t)
		stdout, stderr, restore := main.SwapIO(t)
		code := main.Run(append([]string{"insight", "saved", "compare", "checkout", "--project", "shop"}, args...))
		restore()
		return code, stdout.String(), stderr()
	}
	code, out, errOut := run("--app", "web", "--deployment", "d2")
	for _, want := range []string{"web revision 8", "2. paid", "40.0%", "30.0%", "-10.0 pp", "Also deployed in this period: worker revision 3"} {
		if code != 0 || !strings.Contains(out, want) {
			t.Fatalf("compare = %d, no %q in %q %q", code, want, out, errOut)
		}
	}
	if asked != "app=web&deployment=d2" || savedToken != "" {
		t.Fatalf("asked %q, saved %q", asked, savedToken)
	}
	if code, out, errOut = run("--app", "web", "--save"); code != 0 || savedToken != "token" || !strings.Contains(out, "review-1") {
		t.Fatalf("save = %d %q %q", code, out, errOut)
	}
	if code, _, errOut = run("--app", "idle"); code != 1 || !strings.Contains(errOut, "no deploy to compare around for app idle") {
		t.Fatalf("no deploys = %d %q", code, errOut)
	}
	if code, _, errOut = run(); code != 1 || !strings.Contains(errOut, "--app") {
		t.Fatalf("no app = %d %q", code, errOut)
	}
	early = true
	if code, out, _ = run("--app", "web"); code != 0 || !strings.Contains(out, "ready at 2026-12-28T09:00:00Z") {
		t.Fatalf("too early = %d %q", code, out)
	}
	if code, _, errOut = run("--app", "web", "--save"); code != 1 || !strings.Contains(errOut, "nothing to save yet") {
		t.Fatalf("save too early = %d %q", code, errOut)
	}
}
