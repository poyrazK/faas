package organic

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

func TestOrganicCounters(t *testing.T) {
	count := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_organic_total", Help: "Test events."}, []string{"stage", "engine", "landing"})
	InitCounters(count)
	const series = 4 * 7 * 28 // stages, engines, landing pages
	if n := testutil.CollectAndCount(count); n != series {
		t.Fatalf("initial series = %d", n)
	}
	const valid = `{"stage":"organic_landing","engine":"google","landing":"docker_hosting"}`
	const origin = "https://gregale.dev"
	for _, tc := range []struct {
		origin, body string
		want         int
	}{
		{origin, valid, 204},
		{origin, `{"stage":"organic_landing","engine":"chatgpt","landing":"free_backend"}`, 204},
		{origin, `{"stage":"organic_first_deploy","engine":"chatgpt","landing":"discord_hosting"}`, 204},
		{origin, strings.Replace(valid, "google", "chatgpt.com", 1), 400},
		{origin, strings.Replace(valid, "google", "claude.ai", 1), 400},
		{origin, strings.Replace(valid, "docker_hosting", "/integrations/chatgpt", 1), 400},
		{"", valid, 403},
		{"https://example.org", valid, 403},
		{origin, strings.Replace(valid, "google", "invalid", 1), 400},
		{origin, strings.Replace(valid, "docker_hosting", "/private", 1), 400},
		{origin, strings.Replace(valid, "organic_landing", "unknown", 1), 400},
		{origin, valid + valid, 400},
		{origin, valid + strings.Repeat(" ", 256), 400},
		{origin, strings.Replace(valid, "{", `{"email":"private",`, 1), 400},
	} {
		r := httptest.NewRequest(http.MethodPost, "/v1/analytics/organic", strings.NewReader(tc.body))
		r.Header.Set("Origin", tc.origin)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		Record(w, r, count)
		if w.Code != tc.want {
			t.Errorf("got %d, want %d for %s", w.Code, tc.want, tc.body)
		}
	}
	if got := testutil.ToFloat64(count.WithLabelValues("organic_landing", "google", "docker_hosting")); got != 1 {
		t.Errorf("landing count = %v", got)
	}
	if got := testutil.ToFloat64(count.WithLabelValues("organic_first_deploy", "chatgpt", "discord_hosting")); got != 1 {
		t.Fatalf("ChatGPT first deployments = %v", got)
	}
	if n := testutil.CollectAndCount(count); n != series {
		t.Fatalf("unexpected series count = %d", n)
	}
}

func TestAIReferralsThroughFirstDeployment(t *testing.T) {
	count := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_organic_total", Help: "Test events."}, []string{"stage", "engine", "landing"})
	for _, engine := range []string{"chatgpt", "claude", "perplexity", "gemini", "copilot"} {
		for _, landing := range []string{"integration_chatgpt", "integration_claude_code"} {
			for _, stage := range []string{"organic_landing", "organic_product_click", "organic_signup", "organic_first_deploy"} {
				event := fmt.Sprintf(`{"stage":%q,"engine":%q,"landing":%q}`, stage, engine, landing)
				req := httptest.NewRequest(http.MethodPost, "/v1/analytics/organic", strings.NewReader(event))
				req.Header.Set("Origin", "https://gregale.dev")
				req.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				Record(w, req, count)
				if w.Code != http.StatusNoContent || testutil.ToFloat64(count.WithLabelValues(stage, engine, landing)) != 1 {
					t.Fatalf("expected one accepted event for %s, got status %d", event, w.Code)
				}
			}
		}
	}
}

func TestDashboardFiltersMatchAcceptedLabels(t *testing.T) {
	for _, path := range []string{"../../../deploy/grafana/organic-conversions.json", "../../../deploy/ansible/roles/grafana/files/organic-conversions.json"} {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var dashboard struct {
			Templating struct {
				List []struct {
					Name    string
					Query   string
					Options []struct{ Value string }
				}
			}
		}
		if err := json.Unmarshal(raw, &dashboard); err != nil {
			t.Fatal(err)
		}
		want := map[string][]string{"engine": organicEngines, "landing": organicLandings}
		for _, filter := range dashboard.Templating.List {
			labels, ok := want[filter.Name]
			if !ok {
				continue
			}
			var options []string
			for _, opt := range filter.Options {
				if opt.Value != "$__all" {
					options = append(options, opt.Value)
				}
			}
			if filter.Query != strings.Join(labels, ",") || !slices.Equal(options, labels) {
				t.Errorf("%s: stale %s labels", path, filter.Name)
			}
			delete(want, filter.Name)
		}
		if len(want) > 0 {
			t.Errorf("%s: missing filters %v", path, want)
		}
	}
}
