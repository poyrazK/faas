package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestPostgresPromotionHistoryKeepsOptInOnEveryPage(t *testing.T) {
	const older = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	const base = "/v1/orgs/acme/projects/shop/environments/production/promotions"
	savedAt := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	expiresAt := savedAt.Add(30 * 24 * time.Hour)
	savedTimeline := api.PostgresPromotionCaptureTimeline{
		Snapshot: api.PostgresPromotionTimelineSnapshot{
			Status: "saved", Code: "timeline_saved", SchemaVersion: 1, SavedAt: &savedAt, ExpiresAt: &expiresAt,
		},
		FollowUp: &api.PostgresPromotionTimelineCall{
			Tool: api.PostgresPromotionTimelineTool,
			Arguments: api.PostgresPromotionTimelineArguments{
				Project: "shop", Environment: "production", PromotionID: older, Saved: true, ByBinding: true,
			},
		},
	}
	var beforeValues []string
	var requests sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method == http.MethodGet && r.URL.Path == base+"/"+older+"/postgres-timeline" {
			if q.Get("saved") != "true" || q.Get("by_binding") != "true" {
				t.Errorf("timeline follow-up lost selectors: %s", r.URL)
			}
			_ = json.NewEncoder(w).Encode(api.PostgresPromotionTimeline{
				PromotionID: older, Project: "shop", Environment: "production", Snapshot: &savedTimeline.Snapshot,
			})
			return
		}
		if r.Method != http.MethodGet || r.URL.Path != base ||
			q.Get("postgres") != "true" || q.Get("limit") != "1" || q.Get("from") != "staging" {
			t.Errorf("unexpected history request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		requests.Lock()
		beforeValues = append(beforeValues, q.Get("before"))
		requests.Unlock()
		page := api.ProjectEnvironmentPromotionListResponse{
			Items: []api.ProjectEnvironmentPromotionSummaryResponse{
				{PromotionID: older, PostgresCapture: &api.PostgresPromotionCaptureHistoryItem{Status: "captured", SavedTimeline: &savedTimeline}},
			},
		}
		if q.Get("before") == "" {
			page.Items[0] = api.ProjectEnvironmentPromotionSummaryResponse{
				PromotionID: "newer", PostgresCapture: &api.PostgresPromotionCaptureHistoryItem{Status: "skipped", Code: "capture_disabled"},
			}
			page.NextBefore = "opaque-cursor"
		}
		_ = json.NewEncoder(w).Encode(page)
	}))
	t.Cleanup(server.Close)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var output bytes.Buffer
	previous := osStdout
	osStdout = &output
	t.Cleanup(func() { osStdout = previous })
	historyArgs := []string{"--profile", "default", "--org", "acme", "environment", "history", "shop", "production", "--postgres",
		"--all", "--limit", "1", "--from", "staging"}
	exit := run(append([]string{"--json"}, historyArgs...))
	requests.Lock()
	cursors := append([]string(nil), beforeValues...)
	requests.Unlock()
	var result api.ProjectEnvironmentPromotionListResponse
	if err := json.Unmarshal(output.Bytes(), &result); exit != 0 || err != nil || len(result.Items) != 2 ||
		result.Items[0].PostgresCapture == nil || result.Items[0].PostgresCapture.Code != "capture_disabled" ||
		result.Items[1].PostgresCapture == nil || !reflect.DeepEqual(result.Items[1].PostgresCapture.SavedTimeline, &savedTimeline) ||
		!reflect.DeepEqual(cursors, []string{"", "opaque-cursor"}) {
		t.Fatalf("unexpected history exit=%d output=%s cursors=%v error=%v", exit, output.String(), cursors, err)
	}
	output.Reset()
	command := "gregale --profile default --org acme postgres promotion-capture timeline " + older + " --project shop --scope production --saved --by-binding"
	if exit := run(historyArgs); exit != 0 || !strings.Contains(output.String(), "TIMELINE") ||
		!strings.Contains(output.String(), command) ||
		!strings.Contains(output.String(), "saved "+savedAt.Format(time.RFC3339)+"  expires "+expiresAt.Format(time.RFC3339)) {
		t.Fatalf("unexpected text history exit=%d output=%s", exit, output.String())
	}
	output.Reset()
	if exit := run(strings.Fields(command)[1:]); exit != 0 || !strings.Contains(output.String(), "Snapshot saved") {
		t.Fatalf("history follow-up failed exit=%d output=%s", exit, output.String())
	}
}
