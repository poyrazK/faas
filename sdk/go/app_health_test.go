package faas_test

// adr: 735

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	faas "github.com/gregale-dev/gregale-go"
)

func TestDebuggingResponseEvidence(t *testing.T) {
	var health faas.AppHealthResponse
	if err := json.Unmarshal([]byte(`{"triage":{"code":"request_errors","summary":"Errors observed","observed_at":"2026-12-03T12:00:00Z","next":{"kind":"request_evidence","deployment_id":"release","request_id":"request"}}}`), &health); err != nil {
		t.Fatal(err)
	}
	triage := health.Triage
	if triage == nil || triage.Code != "request_errors" || triage.ObservedAt != "2026-12-03T12:00:00Z" ||
		triage.Next == nil || *triage.Next != (faas.AppHealthNextAction{Kind: "request_evidence", DeploymentID: "release", RequestID: "request"}) {
		t.Fatalf("health triage was lost: %+v", triage)
	}

	var deployment faas.DeploymentResponse
	if err := json.Unmarshal([]byte(`{"failure_evidence":{"stage":"build","serving_releases":[{"deployment_id":"release","revision":3,"traffic_percent":100}]}}`), &deployment); err != nil {
		t.Fatal(err)
	}
	failure := deployment.FailureEvidence
	if failure == nil || failure.Stage != "build" || failure.ServingReleases == nil || len(*failure.ServingReleases) != 1 ||
		(*failure.ServingReleases)[0] != (faas.DeploymentServingRelease{DeploymentID: "release", Revision: 3, TrafficPercent: 100}) {
		t.Fatalf("deployment failure evidence was lost: %+v", failure)
	}
	var noTraffic, unknownTraffic faas.DeploymentFailureEvidence
	if err := json.Unmarshal([]byte(`{"serving_releases":[]}`), &noTraffic); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{"stage":"build"}`), &unknownTraffic); err != nil {
		t.Fatal(err)
	}
	if noTraffic.ServingReleases == nil || len(*noTraffic.ServingReleases) != 0 || unknownTraffic.ServingReleases != nil {
		t.Fatal("empty serving traffic and unavailable traffic must remain distinguishable")
	}
}

// ADR-735: receivers can decode a change and retrieve its retained observation.
func TestAppHealthNotificationSavedEvidence(t *testing.T) {
	var payload faas.AppHealthChangedWebhookPayload
	err := json.Unmarshal([]byte(`{"version":1,"app_id":"app","scope":"default","transition_id":"transition","transition_observed_at":"2026-10-05T10:00:00Z","previous_status":"healthy","status":"unhealthy","change":"worsened","phase":"serving","evaluated_at":"2026-10-05T10:00:00Z","queued_at":"2026-10-05T10:00:00Z","coalesced":false,"cooldown_seconds":300,"serving_deployment_ids":[],"history_path":"/v1/apps/demo/health/history"}`), &payload)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != payload.HistoryPath || r.URL.Query().Get("before") != "cursor&value" || r.URL.Query().Get("limit") != "2" || r.Header.Get("Authorization") != "Bearer test-token" {
			t.Error("history request lost notification path, cursor or authentication", r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(faas.AppHealthHistoryPage{AppID: payload.AppID, Scope: payload.Scope,
			Entries: []faas.AppHealthHistoryEntry{{ID: payload.TransitionID, Kind: "transition", ObservedAt: payload.TransitionObservedAt, Assessment: faas.AppHealthResponse{Status: payload.Status}}}})
	}))
	defer server.Close()
	client, err := faas.NewClient(server.URL, "test-token")
	if err != nil {
		t.Fatal(err)
	}
	page, err := client.ListAppHealthHistory(context.Background(), "demo", 2, "cursor&value")
	if err != nil || len(page.Entries) != 1 || page.Entries[0].ID != payload.TransitionID || page.Entries[0].Assessment.Status != "unhealthy" || payload.Change != "worsened" {
		t.Fatal("notification provenance lost", page, payload, err)
	}
}
