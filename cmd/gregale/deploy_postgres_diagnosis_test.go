package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestFailedMigrationPrintsScopedPostgresDiagnosis(t *testing.T) {
	const scope = "staging"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet || req.URL.Query().Get("environment") != scope {
			t.Errorf("unexpected request %s %s", req.Method, req.URL)
		}
		switch req.URL.Path {
		case "/v1/apps/checkout/resource-inventory":
			_ = json.NewEncoder(w).Encode(api.AppResourceInventoryResponse{AppID: "app-1", Scope: scope, Kind: "databases",
				Items: []api.AppResourceInventoryItem{{ID: "db-1", AppID: "app-1", Scope: scope,
					Binding: &api.AppResourceInventoryBinding{DatabaseID: "db-1", AppID: "app-1", Scope: scope, Access: "read_write", EnvironmentKey: "ORDERS_URL", State: "ready"}},
					{ID: "db-2", AppID: "app-1", Scope: scope,
						Binding: &api.AppResourceInventoryBinding{DatabaseID: "db-2", AppID: "app-1", Scope: scope, Access: "read_write", EnvironmentKey: "UNRELATED_URL", State: "ready"}},
				}})
		case "/v1/apps/checkout/release-review":
			_ = json.NewEncoder(w).Encode(api.AppReleaseReview{AppID: "app-1", Scope: scope,
				LatestDeploymentID: "latest-elsewhere", ServingDeploymentIDs: []string{"stage-live"}})
		default:
			t.Errorf("unexpected path %s", req.URL)
			http.NotFound(w, req)
		}
	}))
	defer srv.Close()
	client := api.NewClient(srv.URL, "test")
	var out bytes.Buffer
	deployment := api.DeploymentResponse{ID: "stage-failed", AppID: "app-1", Scope: scope, Status: "failed",
		ErrorCode: api.CodeReleaseCommandFailed, Release: &api.DeploymentRelease{Status: "failed",
			MigrationDatabases: []api.ReleaseDatabaseRef{{ID: "db-1", Name: "orders"}}}}
	printPostgresReleaseDiagnosis(t.Context(), client, &out, "checkout", deployment)
	for _, want := range []string{"gregale postgres doctor db-1 --app checkout --scope staging --env ORDERS_URL", "Still serving in staging: stage-live"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output %q lacks %q", &out, want)
		}
	}
	if strings.Contains(out.String(), "UNRELATED_URL") || strings.Contains(out.String(), "latest-elsewhere") {
		t.Fatalf("unrelated diagnostic output: %s", &out)
	}
}
