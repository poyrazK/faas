package apidserver

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/publicstatus"
	"github.com/onebox-faas/faas/pkg/state"
)

// wakeAccountsProm serves the status queries with a wake p95 of 716 ms over
// target. The over-target apps query returns overTarget as app-labelled
// samples, or fails when fail is set.
func wakeAccountsProm(t *testing.T, overTarget []string, fail bool) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query().Get("query")
		switch {
		case strings.Contains(query, "gateway_platform_wake_over_target_total"):
			if fail {
				http.Error(w, "down", http.StatusInternalServerError)
				return
			}
			result := make([]map[string]any, 0, len(overTarget))
			for _, app := range overTarget {
				result = append(result, map[string]any{"metric": map[string]string{"app": app}, "value": []any{1700000000, "1"}})
			}
			body, err := json.Marshal(map[string]any{"status": "success", "data": map[string]any{"resultType": "vector", "result": result}})
			if err != nil {
				t.Errorf("marshal over-target result: %v", err)
			}
			_, _ = w.Write(body)
		case strings.Contains(query, "ALERTS"):
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[]}}`))
		case strings.Contains(query, "gateway_platform_wake_latency_seconds_bucket"):
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[{"value":[1700000000,"716"]}]}}`))
		default:
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[{"value":[1700000000,"100"]}]}}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// TestWakeBreachNeedsTwoAccounts: ADR-20261219122834. A wake p95 above
// target degrades App execution only when the over-target wakes came from
// apps of two or more accounts. On 2026-12-19 one free-plan app's slow first
// replies after restore set the public p95 during a rollout. A deleted app
// counts as its own account; a failed query, or a window in which no app is
// named (gateways older than the ADR), keeps the breach. The published p95
// is unchanged either way.
func TestWakeBreachNeedsTwoAccounts(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	for _, app := range []state.App{
		{ID: "app-a1", AccountID: "acct-a", Slug: "a-one", Type: state.AppTypeApp},
		{ID: "app-a2", AccountID: "acct-a", Slug: "a-two", Type: state.AppTypeApp},
		{ID: "app-b1", AccountID: "acct-b", Slug: "b-one", Type: state.AppTypeApp},
	} {
		if _, err := store.CreateApp(ctx, app); err != nil {
			t.Fatalf("create app %s: %v", app.ID, err)
		}
	}
	for _, tc := range []struct {
		name       string
		overTarget []string
		fail       bool
		want       publicstatus.State
	}{
		{name: "one account's apps", overTarget: []string{"app-a1", "app-a2"}, want: publicstatus.StateOperational},
		{name: "two accounts", overTarget: []string{"app-a1", "app-b1"}, want: publicstatus.StateDegraded},
		{name: "a deleted app counts as its own account", overTarget: []string{"app-a1", "app-gone"}, want: publicstatus.StateDegraded},
		{name: "no app named", want: publicstatus.StateDegraded},
		{name: "over-target query fails", fail: true, want: publicstatus.StateDegraded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newStatusCacheWithStore(wakeAccountsProm(t, tc.overTarget, tc.fail), store, slog.Default())
			snap, err := c.getEvaluation(ctx)
			if err != nil {
				t.Fatalf("evaluate: %v", err)
			}
			if got := snap.states[publicstatus.ComponentAppExecution]; got != tc.want {
				t.Errorf("app_execution = %q, want %q", got, tc.want)
			}
			if snap.legacy.WakeP95MS == nil || *snap.legacy.WakeP95MS != 716 {
				t.Errorf("published wake p95 = %v, want 716", snap.legacy.WakeP95MS)
			}
		})
	}
}

// TestWakeBreachAccountsSkippedUnderTarget: the over-target apps are only
// looked up while the wake p95 is above target.
func TestWakeBreachAccountsSkippedUnderTarget(t *testing.T) {
	queried := false
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query().Get("query")
		if strings.Contains(query, "gateway_platform_wake_over_target_total") {
			queried = true
		}
		switch {
		case strings.Contains(query, "ALERTS"):
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[]}}`))
		case strings.Contains(query, "gateway_platform_wake_latency_seconds_bucket"):
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[{"value":[1700000000,"120"]}]}}`))
		default:
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[{"value":[1700000000,"100"]}]}}`))
		}
	}))
	t.Cleanup(prom.Close)
	c := newStatusCacheWithStore(prom.URL, state.NewMemStore(), slog.Default())
	snap, err := c.getEvaluation(context.Background())
	if err != nil {
		t.Fatalf("evaluate: %v", err)
	}
	if queried {
		t.Error("over-target apps queried while wake p95 is under target")
	}
	if got := snap.states[publicstatus.ComponentAppExecution]; got != publicstatus.StateOperational {
		t.Errorf("app_execution = %q, want operational", got)
	}
}
