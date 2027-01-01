package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261223220000 — `ai evaluate --every` sets a target's schedule;
// schedules lists it with why it paused or skipped, unschedule ends it.
func TestAIEvaluateSchedules(t *testing.T) {
	const base = "/v1/outbound/ai-routes/route-1/evaluation-schedules"
	var put api.PutOutboundAIEvaluationScheduleRequest
	var calls []string
	next, last, paused := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC), "eval-1", api.OutboundAIEvaluationPausedTargetChanged
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		schedule := api.OutboundAIEvaluationSchedule{RouteID: "route-1", Target: 2, EveryHours: 24, SampleSize: 200, NextRunAt: &next}
		switch r.Method {
		case http.MethodPut:
			_ = json.NewDecoder(r.Body).Decode(&put)
			_ = json.NewEncoder(w).Encode(schedule)
		case http.MethodGet:
			stopped := schedule
			stopped.Target, stopped.NextRunAt, stopped.PausedReason, stopped.LastEvaluationID = 3, nil, &paused, &last
			_ = json.NewEncoder(w).Encode(api.OutboundAIEvaluationScheduleList{Items: []api.OutboundAIEvaluationSchedule{schedule, stopped}})
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	t.Cleanup(srv.Close)
	run := func(args ...string) (int, string) { return runSessionCLI(t, srv, args...) }
	set := []string{"ai", "evaluate", "route-1", "--position", "2", "--judge", "judge-1", "--judge-model", "gpt-5", "--sample", "200"}
	for _, extra := range [][]string{{"--every", "1h"}, {"--every", "90m"}, {"--every", "200h"}, {"--every", "24h", "--canary-percent", "10"}, {"--every", "24h", "--no-wait"}} {
		if code, _ := run(append(append([]string{}, set...), extra...)...); code == 0 {
			t.Errorf("accepted %v", extra)
		}
	}
	if len(calls) != 0 {
		t.Fatalf("a refused command called the API: %v", calls)
	}
	if code, out := run(append(append([]string{}, set...), "--every", "24h")...); code != 0 || !strings.Contains(out, "every 24h") || !strings.Contains(out, "2026-12-24T00:00:00Z") {
		t.Fatalf("schedule = %d %q", code, out)
	}
	if put.JudgeIntegrationID != "judge-1" || put.EveryHours == nil || *put.EveryHours != 24 || *put.SampleSize != 200 {
		t.Fatalf("request = %+v", put)
	}
	if code, out := run("ai", "evaluate", "schedules", "route-1"); code != 0 || !strings.Contains(out, "paused: target_changed") || !strings.Contains(out, "eval-1") {
		t.Fatalf("schedules = %d %q", code, out)
	}
	if code, _ := run("ai", "evaluate", "unschedule", "route-1"); code == 0 {
		t.Fatal("unschedule without a position")
	}
	if code, out := run("ai", "evaluate", "unschedule", "route-1", "--position", "2"); code != 0 {
		t.Fatalf("unschedule = %d %q", code, out)
	}
	if got := strings.Join(calls, ","); got != "PUT "+base+"/2,GET "+base+",DELETE "+base+"/2" {
		t.Fatalf("calls = %s", got)
	}
}
