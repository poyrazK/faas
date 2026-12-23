package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestDeploymentHistoryConsumersKeepBoundaryTies(t *testing.T) {
	at := time.Date(2026, 12, 17, 12, 0, 0, 123456000, time.UTC)
	stamp := at.Format(time.RFC3339Nano)
	id := func(n int) string { return fmt.Sprintf("e525bc90-6292-4eed-ab7e-%012x", n) }
	for _, name := range []string{"inspect", "logs", "preview"} {
		t.Run(name, func(t *testing.T) {
			limit := 10
			if name == "preview" {
				limit = 200
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var page api.DeploymentListResponse
				switch r.URL.Query().Get("before") {
				case "":
					for i := limit + 1; i >= 2; i-- {
						page.Items = append(page.Items, api.DeploymentResponse{ID: id(i), Status: "live", CreatedAt: stamp})
					}
					page.NextBefore, page.NextCursor = stamp, api.DeploymentCursor(at, id(2))
				case api.DeploymentCursor(at, id(2)):
					page.Items = []api.DeploymentResponse{{ID: id(1), Status: "failed", CreatedAt: stamp}}
				default:
					t.Error("lost the deployment ID at the page boundary")
					http.Error(w, "unexpected cursor", http.StatusBadRequest)
					return
				}
				_ = json.NewEncoder(w).Encode(page)
			}))
			defer server.Close()
			client := NewClient(server.URL, "fp_test")
			var dep *api.DeploymentResponse
			var err error
			switch name {
			case "preview":
				rows, err := previewDeploymentInventory(t.Context(), client, "alpha")
				if err != nil || len(rows) != limit+1 || rows[limit].ID != id(1) {
					t.Fatalf("preview returned %d rows, err=%v", len(rows), err)
				}
				return
			case "inspect":
				dep, err = findLatestFailedDeployment(client, "alpha", 2)
			case "logs":
				dep, err = selectLatestLogFailure(t.Context(), client, "alpha")
			}
			if err != nil || dep == nil || dep.ID != id(1) {
				t.Fatalf("missing failure on page two: %+v, err=%v", dep, err)
			}
		})
	}
}
