package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestClientReleasePerformanceSnapshots(t *testing.T) {
	const path = "/v1/apps/shop/release-performance-snapshots"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.RequestURI() {
		case "GET " + path + "?before=snapshot-cursor&deployment_id=deployment":
			_, _ = w.Write([]byte(`{"snapshots":[{"id":"saved"}],"next_before":"older"}`))
		case "GET " + path + "?after=stage-cursor&deployment_id=deployment&view=rollout_stages":
			_, _ = w.Write([]byte(`{"snapshots":[],"rollout_stages":[{"snapshot_id":"saved"}],"next_after":"newer"}`))
		case "GET " + path + "/saved":
			_, _ = w.Write([]byte(`{"id":"saved","evidence_status":"available"}`))
		case "POST " + path:
			var req api.SaveReleasePerformanceSnapshotRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.TraceComparisons) != 1 {
				t.Errorf("save request = %+v, %v", req, err)
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"saved"}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.RequestURI())
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := api.NewClient(srv.URL, "token")
	page, err := client.ListAppReleasePerformanceSnapshots(t.Context(), "shop", "deployment", api.ListReleasePerformanceSnapshotsOptions{Before: "snapshot-cursor"})
	if err != nil || len(page.Snapshots) != 1 || page.Snapshots[0].ID != "saved" || page.NextBefore != "older" {
		t.Fatalf("snapshot page = %+v, %v", page, err)
	}
	stages, err := client.ListAppReleasePerformanceSnapshots(t.Context(), "shop", "deployment", api.ListReleasePerformanceSnapshotsOptions{RolloutStages: true, After: "stage-cursor"})
	if err != nil || stages.RolloutStages == nil || len(*stages.RolloutStages) != 1 ||
		(*stages.RolloutStages)[0].SnapshotID != "saved" || stages.NextAfter != "newer" {
		t.Fatalf("stage page = %+v, %v", stages, err)
	}
	snapshot, err := client.GetAppReleasePerformanceSnapshot(t.Context(), "shop", "saved")
	if err != nil || snapshot.ID != "saved" || snapshot.EvidenceStatus != api.ReleasePerformanceEvidenceAvailable {
		t.Fatalf("snapshot = %+v, %v", snapshot, err)
	}
	saved, err := client.SaveAppReleasePerformanceSnapshot(t.Context(), "shop", api.SaveReleasePerformanceSnapshotRequest{
		TraceComparisons: []api.DebugCompareResponse{{}},
	})
	if err != nil || saved.ID != "saved" {
		t.Fatalf("saved snapshot = %+v, %v", saved, err)
	}
}
