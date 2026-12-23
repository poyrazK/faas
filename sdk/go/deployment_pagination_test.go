package faas_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	faas "github.com/gregale-dev/gregale-go"
)

func TestDeploymentPagination(t *testing.T) {
	const stamp = "2026-12-17T12:00:00.123456Z"
	// Exercise URL escaping and exact replay of an opaque cursor.
	const boundary = "d1.opaque+cursor/with=padding"
	for _, endpoint := range []string{"app", "account"} {
		for _, scenario := range []string{"ties", "legacy", "downgrade", "cycle"} {
			t.Run(endpoint+"/"+scenario, func(t *testing.T) {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var page faas.DeploymentListResponse
					switch r.URL.Query().Get("before") {
					case "":
						for i := 201; i >= 2; i-- {
							page.Items = append(page.Items, faas.DeploymentResponse{ID: fmt.Sprint(i), CreatedAt: stamp})
						}
						page.NextBefore = stamp
						if scenario != "legacy" {
							page.NextCursor = boundary
						}
					case stamp:
						if scenario != "legacy" {
							t.Error("keyset walk lost its tie-breaker")
						}
						page.Items = []faas.DeploymentResponse{{ID: "1", CreatedAt: "2026-12-16T12:00:00Z"}}
					case boundary:
						page.Items = []faas.DeploymentResponse{{ID: "1", CreatedAt: stamp}}
						switch scenario {
						case "downgrade":
							page.NextBefore = stamp
						case "cycle":
							page.NextCursor = boundary
						}
					default:
						t.Error("unexpected cursor")
						http.Error(w, "invalid cursor", http.StatusBadRequest)
						return
					}
					_ = json.NewEncoder(w).Encode(page)
				}))
				defer server.Close()
				client, err := faas.NewClient(server.URL, "")
				if err != nil {
					t.Fatal(err)
				}
				var rows []faas.DeploymentResponse
				if endpoint == "app" {
					rows, err = client.ListAppDeploymentsAll(context.Background(), "alpha")
				} else {
					rows, err = client.ListDeploymentsAll(context.Background())
				}
				if scenario == "cycle" || scenario == "downgrade" {
					if err == nil || len(rows) != 200 {
						t.Fatalf("invalid page accepted: rows=%d err=%v", len(rows), err)
					}
					return
				}
				if err != nil || len(rows) != 201 || rows[199].ID != "2" || rows[200].ID != "1" {
					t.Fatalf("incomplete history: rows=%d err=%v", len(rows), err)
				}
			})
		}
	}
}
