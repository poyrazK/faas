package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestPostgresPromotionVerificationCommand(t *testing.T) {
	const promotion = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != http.MethodGet || r.URL.Path != "/v1/orgs/acme/projects/shop/environments/production/promotions/"+promotion+"/postgres-verification" ||
			q.Get("min_slowdown_percent") != "40" || q.Get("min_added_ms_per_minute") != "1000" {
			t.Errorf("unexpected verification request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		report := api.PostgresPromotionVerification{
			PromotionID: promotion, Project: "shop", Environment: "production",
			Status: api.PostgresPromotionVerificationRegressed, Code: "query_regression_detected",
			Thresholds: api.PostgresPromotionQueryAlertThresholds{MinLatencyIncreasePercent: 40, MinAddedExecutionMSPerMinute: 1000},
		}
		if q.Get("explain") == "true" {
			report.Explanation = &api.PostgresPromotionVerificationExplanation{
				Scope: "database_wide", MatchingQueryCount: 1, BeforeCoveragePercent: 88, AfterCoveragePercent: 95,
				Queries: []api.PostgresPromotionVerificationQuery{{QueryID: "123", AddedExecutionMSPerMinute: 2400}},
			}
		}
		_ = json.NewEncoder(w).Encode(report)
	}))
	t.Cleanup(server.Close)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var out bytes.Buffer
	previous := osStdout
	osStdout = &out
	t.Cleanup(func() { osStdout = previous })
	args := []string{"--org", "acme", "postgres", "promotion-capture", "verify", promotion,
		"--project", "shop", "--scope", "production", "--min-slowdown-percent", "40"}
	for _, explain := range []bool{false, true} {
		out.Reset()
		command := append([]string{"--json"}, args...)
		if explain {
			command = append(command, "--explain")
		}
		code := run(command)
		var report api.PostgresPromotionVerification
		if err := json.Unmarshal(out.Bytes(), &report); code != 1 || err != nil ||
			report.PromotionID != promotion || report.Status != api.PostgresPromotionVerificationRegressed ||
			(report.Explanation != nil) != explain {
			t.Fatalf("verification exit %d, response %s: %v", code, out.String(), err)
		}
	}
	out.Reset()
	if code := run(append(args, "--explain")); code != 1 ||
		!strings.Contains(out.String(), "Database-wide sample coverage 88.0% before and 95.0% after") ||
		!strings.Contains(out.String(), "Query 123") {
		t.Fatalf("verification text exit %d, response %s", code, out.String())
	}
}

func TestPostgresPromotionVerificationTimeoutBeforeFirstRead(t *testing.T) {
	const promotion = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		api.WriteProblem(w, api.ErrCapacity("verification catalog unavailable").WithHeader("Retry-After", "60"))
	}))
	t.Cleanup(server.Close)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var out bytes.Buffer
	previous := osStdout
	osStdout = &out
	t.Cleanup(func() { osStdout = previous })

	code := run([]string{"--json", "postgres", "promotion-capture", "verify", promotion, "--project", "shop",
		"--scope", "production", "--min-slowdown-percent", "40", "--wait", "--timeout", "1s"})
	var report api.PostgresPromotionVerification
	if err := json.Unmarshal(out.Bytes(), &report); code != 1 || err != nil || reads.Load() == 0 ||
		report.Status != api.PostgresPromotionVerificationTimedOut || report.Code != "verification_wait_timeout" ||
		report.PromotionID != promotion || report.Project != "shop" || report.Environment != "production" ||
		report.Thresholds.MinLatencyIncreasePercent != 40 || report.CheckedAt.IsZero() || report.TargetReleaseID != "" {
		t.Fatalf("first-read timeout exit %d, reads %d, response %s (%v)", code, reads.Load(), &out, err)
	}
}

func TestPostgresPromotionVerificationWaitTimeout(t *testing.T) {
	report := api.PostgresPromotionVerification{Status: api.PostgresPromotionVerificationPending, Code: "waiting_for_samples"}
	for _, wait := range []bool{false, true} {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Millisecond)
		calls := 0
		result, err := waitForPostgresPromotionVerification(ctx, wait, func(context.Context) (api.PostgresPromotionVerification, error) {
			calls++
			return report, nil
		})
		cancel()
		want := report.Status
		if wait {
			want = api.PostgresPromotionVerificationTimedOut
		}
		if err != nil || result.Status != want || calls != 1 {
			t.Fatalf("wait %t returned %+v, error %v, calls %d", wait, result, err, calls)
		}
	}
}

func TestPostgresPromotionVerificationWaitRetriesReads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
		defer cancel()
		temporary := &api.APIError{Problem: *api.ErrCapacity("verification catalog unavailable")}
		passed := api.PostgresPromotionVerification{PromotionID: "promotion", Status: api.PostgresPromotionVerificationPassed}
		var calls []time.Duration
		read := func(context.Context) (api.PostgresPromotionVerification, error) {
			calls = append(calls, time.Since(start))
			switch len(calls) {
			case 1:
				return api.PostgresPromotionVerification{}, api.WithReadRetryAt(temporary, time.Now().Add(20*time.Second))
			case 2:
				now := time.Now()
				retryAt := now.Add(15 * time.Second)
				return api.PostgresPromotionVerification{PromotionID: "promotion", Status: api.PostgresPromotionVerificationPending,
					CheckedAt: now, RetryAt: &retryAt}, nil
			case 3:
				return api.PostgresPromotionVerification{}, api.WithReadRetryAt(temporary, time.Now().Add(30*time.Second))
			case 4:
				return passed, nil
			default:
				t.Fatalf("unexpected status read at %s", time.Since(start))
				return api.PostgresPromotionVerification{}, nil
			}
		}
		report, err := waitForPostgresPromotionVerification(ctx, true, read)
		want := []time.Duration{0, 20 * time.Second, 35 * time.Second, 65 * time.Second}
		if err != nil || report.Status != passed.Status || report.PromotionID != passed.PromotionID || !slices.Equal(calls, want) {
			t.Fatalf("wait returned %+v with %v after reads at %v, want %v", report, err, calls, want)
		}

		calls = nil
		_, err = waitForPostgresPromotionVerification(ctx, false, read)
		if !api.TransientReadError(err) || len(calls) != 1 {
			t.Fatalf("one-shot verification returned %v after %d reads", err, len(calls))
		}

		calls = nil
		timeout, stop := context.WithTimeout(ctx, 24*time.Second)
		defer stop()
		report, err = waitForPostgresPromotionVerification(timeout, true, read)
		if err != nil || report.Status != api.PostgresPromotionVerificationTimedOut || report.PromotionID != "promotion" || len(calls) != 2 {
			t.Fatalf("deadline failed to retain the last pending report: %+v (%v) after %d reads", report, err, len(calls))
		}
	})
}

func TestPostgresPromotionTimelineCommand(t *testing.T) {
	const promotion = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	const database = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	const from = "2026-12-05T12:00:00Z"
	const until = "2026-12-05T12:30:00Z"
	start, _ := time.Parse(time.RFC3339, from)
	end, _ := time.Parse(time.RFC3339, until)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected method %s", r.Method)
			http.NotFound(w, r)
			return
		}
		switch r.URL.Path {
		case "/v1/orgs/acme/postgres/databases":
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresDatabaseList{Items: []api.ManagedPostgresDatabase{{ID: database, Name: "orders"}}})
		case "/v1/orgs/acme/postgres/databases/" + database + "/errors":
			query := r.URL.Query()
			if query.Get("binding") != "unattributed" || query.Get("from") != from || query.Get("until") != until ||
				query.Get("sqlstate") != "40P01" || query.Has("since_seconds") {
				t.Errorf("unexpected exact error window %s", r.URL)
			}
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresErrorHistory{
				DatabaseID: database, Since: start, Until: &end, RetentionStatus: "retained",
				Events: []api.ManagedPostgresQueryError{{SQLState: "40P01", ObservedAt: start}},
			})
		case "/v1/orgs/acme/projects/shop/environments/production/promotions/" + promotion + "/postgres-timeline":
			report := api.PostgresPromotionTimeline{
				PromotionID: promotion, Project: "shop", Environment: "production",
				Events: []api.PostgresPromotionTimelineEvent{{Kind: "database_compute_started", Source: "compute_activity", Phase: "rollout"}},
			}
			if r.URL.Query().Get("by_binding") == "true" {
				report.Sources.QueryErrors.ByBinding = &api.PostgresPromotionTimelineBindingBreakdown{
					Groups: []api.PostgresPromotionTimelineBindingGroup{{Kind: "unattributed", After: &api.PostgresPromotionTimelineBindingWindow{
						Counts:   api.PostgresPromotionTimelineSQLStateCounts{Deadlock: 2},
						FollowUp: &api.ManagedPostgresErrorHistoryWindow{DatabaseID: database, Binding: "unattributed", From: start, Until: end},
					}}},
				}
			}
			if r.URL.Query().Get("saved") == "true" {
				report.Snapshot = &api.PostgresPromotionTimelineSnapshot{
					Status: "saved", Code: "timeline_saved", SchemaVersion: 1, SavedAt: &start, ExpiresAt: &end,
				}
				if groups := report.Sources.QueryErrors.ByBinding; groups != nil {
					groups.Groups[0].After.FollowUp = nil
				}
			}
			_ = json.NewEncoder(w).Encode(report)
		default:
			t.Errorf("unexpected timeline request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var out bytes.Buffer
	previous := osStdout
	osStdout = &out
	t.Cleanup(func() { osStdout = previous })
	args := []string{"--org", "acme", "postgres", "promotion-capture", "timeline", promotion, "--project", "shop", "--scope", "production"}
	code := run(append(append([]string{"--json"}, args...), "--by-binding"))
	var report api.PostgresPromotionTimeline
	if err := json.Unmarshal(out.Bytes(), &report); code != 0 || err != nil || report.PromotionID != promotion ||
		len(report.Events) != 1 || report.Events[0].Phase != "rollout" || report.Sources.QueryErrors.ByBinding == nil ||
		len(report.Sources.QueryErrors.ByBinding.Groups) != 1 || report.Sources.QueryErrors.ByBinding.Groups[0].After.Counts.Deadlock != 2 {
		t.Fatalf("timeline exit %d, response %s: %v", code, out.String(), err)
	}
	out.Reset()
	if code := run(append(args, "--by-binding")); code != 0 || !strings.Contains(out.String(), "database compute started") ||
		!strings.Contains(out.String(), "rollout") || !strings.Contains(out.String(), "--binding unattributed") {
		t.Fatalf("timeline text exit %d, response %s", code, out.String())
	}
	out.Reset()
	if code := run(append(args, "--saved", "--by-binding")); code != 0 ||
		!strings.Contains(out.String(), "Saved at "+from) || !strings.Contains(out.String(), "Expires at "+until) ||
		!strings.Contains(out.String(), "unattributed") || strings.Contains(out.String(), "Inspect after window") {
		t.Fatalf("saved timeline exit %d, response %s", code, out.String())
	}
	out.Reset()
	code = run([]string{"--json", "--org", "acme", "postgres", "errors", database, "--from", from, "--until", until, "--binding", "unattributed", "--sqlstate", "40P01"})
	var history api.ManagedPostgresErrorHistory
	if err := json.Unmarshal(out.Bytes(), &history); code != 0 || err != nil || history.RetentionStatus != "retained" ||
		len(history.Events) != 1 || history.Events[0].SQLState != "40P01" {
		t.Fatalf("drill-down exit %d, response %s: %v", code, out.String(), err)
	}
}
