package edgerules

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/promql"
)

type wakeImpactHTTP func(*http.Request) (*http.Response, error)

func (f wakeImpactHTTP) Do(r *http.Request) (*http.Response, error) { return f(r) }

func TestCacheWakeRefillPauseImpactUsesSettledEqualWindows(t *testing.T) {
	const app = "89828a83-5ddb-428a-bde2-66e3e0472f79"
	const rule = "2cb07271-ee06-4d89-94f7-76aa6ce286ef"
	pause := time.Date(2026, 10, 14, 12, 17, 0, 0, time.UTC)
	earlier := pause.Add(-48 * time.Hour)
	beforeEnd := pause.Truncate(time.Hour)
	afterStart := beforeEnd.Add(time.Hour)
	afterEnd := afterStart.Add(24 * time.Hour)
	plan := api.CacheDeployPlan{
		Host: "shop.example", RefillAfterWake: true, Version: earlier.Format(time.RFC3339Nano), WakeRefillEnabledAt: earlier,
		WakeRefillControls: map[string]api.CacheWakeRefillControl{rule: {Paused: true, ChangedAt: pause}},
	}
	var reads int
	client := promql.NewClient("http://metrics.example", wakeImpactHTTP(func(r *http.Request) (*http.Response, error) {
		query := r.URL.Query()
		if !strings.Contains(query.Get("query"), `host="shop.example"`) || !strings.Contains(query.Get("query"), rule) ||
			!strings.Contains(query.Get("query"), "[24h]") {
			t.Errorf("query leaked its comparison scope: %s", r.URL)
		}
		if expression := query.Get("query"); !strings.Contains(expression, "max_over_time(") ||
			!strings.Contains(expression, "unless count_over_time(") || !strings.Contains(expression, "[5m] offset 24h") ||
			!strings.Contains(expression, "or increase(") {
			t.Errorf("query does not distinguish new and previously scraped counters: %s", expression)
		}
		until, wakes, origin := beforeEnd, 4, 25
		if reads > 0 {
			until, wakes, origin = afterEnd, 8, 0
		}
		reads++
		if got := query.Get("time"); got != until.Format(time.RFC3339Nano) {
			t.Errorf("query time = %s, want %s", got, until)
		}
		body := fmt.Sprintf(`{"status":"success","data":{"resultType":"vector","result":[
          {"metric":{"outcome":"eligible"},"value":[0,"1000"]},
          {"metric":{"outcome":"wake"},"value":[0,"%d"]},
          {"metric":{"outcome":"wake_refill_origin"},"value":[0,"%d"]}
        ]}}`, wakes, origin)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	}))
	if impact := CacheWakeRefillPauseImpact(t.Context(), client, app, rule, plan, earlier, afterEnd); impact.State != "collecting" || reads != 0 {
		t.Fatalf("unsettled comparison = %+v, reads %d", impact, reads)
	}
	impact := CacheWakeRefillPauseImpact(t.Context(), client, app, rule, plan, earlier, afterEnd.Add(3*time.Minute))
	if impact.State != "ready" || reads != 2 || impact.Before.ExtraOriginGETs != 25 || impact.After.ExtraOriginGETs != 0 ||
		impact.Before.Wakes != 4 || impact.After.Wakes != 8 || !impact.Before.From.Equal(beforeEnd.Add(-24*time.Hour)) ||
		!impact.After.From.Equal(afterStart) {
		t.Fatalf("measured impact = %+v, reads %d", impact, reads)
	}
	recentResume := pause.Add(-time.Hour)
	plan.WakeRefillControls[rule] = api.CacheWakeRefillControl{Paused: true, ChangedAt: pause, EnabledSince: &recentResume}
	if impact := CacheWakeRefillPauseImpact(t.Context(), client, app, rule, plan, earlier, afterEnd.Add(time.Hour)); impact.State != "baseline_unavailable" || reads != 2 {
		t.Fatalf("a previous pause contaminated comparison: %+v", impact)
	}
}
