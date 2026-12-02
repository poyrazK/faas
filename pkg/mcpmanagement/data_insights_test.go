package mcpmanagement

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/dataapiinsights"
)

func TestDataInsightsRanksShapesWithLiveIndexAdvice(t *testing.T) {
	shape := dataapiinsights.Shape{Projection: []string{"*"}, Filters: []dataapiinsights.Filter{{Column: "owner", Operator: "eq"}}, Order: []dataapiinsights.Order{}, Count: "none"}
	raw, _ := json.Marshal([]any{"GET", "api.notes", "relation", shape})
	sum := sha256.Sum256(raw)
	var stream strings.Builder
	for i := 1; i <= 5; i++ {
		line, _ := json.Marshal(map[string]any{"time": time.Now().UTC().Add(-time.Minute).Format(time.RFC3339Nano), "event": "data_api_request",
			"request_id": fmt.Sprintf("00000000-0000-4000-8000-%012d", i), "method": "GET", "route": "rest", "status": 200, "duration_ms": 120, "outcome": "completed",
			"operation": "api.notes", "operation_kind": "relation", "query_shape_id": hex.EncodeToString(sum[:]), "query_shape": shape})
		fmt.Fprintf(&stream, "event: log\ndata: %s\n\n", line)
	}
	stream.WriteString("event: end\ndata: {}\n\n")
	var since string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/apps/notes-data/logs":
			since = r.URL.Query().Get("since")
			_, _ = fmt.Fprint(w, stream.String())
		case "/v1/apps/notes-data/data-api/mcp/read":
			var req api.DataAPIMCPRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.Operation != api.DataAPIMCPIndexes {
				t.Errorf("operation %q", req.Operation)
			}
			_ = json.NewEncoder(w).Encode(api.DataAPIMCPResponse{App: "notes-data", Status: 200, Body: json.RawMessage(`{"version":1,"tables":[{"schema":"api","name":"notes","rows":20000,"size_bytes":1048576,"indexes":[]}]}`)})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(backend.Close)
	_, m, err := newManagementServer(api.NewClient(backend.URL, testToken), Options{APIBase: backend.URL, Token: testToken, agentKey: true, Capabilities: []string{api.ScopeDataRead}, Toolsets: []string{ToolsetAll}})
	if err != nil {
		t.Fatal(err)
	}
	if !m.toolNames["gregale_get_data_insights"] || m.toolWrites["gregale_get_data_insights"] {
		t.Fatal("data:read catalog lacks gregale_get_data_insights as a read tool")
	}
	out, err := m.getDataInsights(t.Context(), dataInsightsArgs{App: "notes-data", Since: "2h"})
	if err != nil {
		t.Fatal(err)
	}
	report := out.(dataapiinsights.Report)
	if report.Indexes != dataapiinsights.IndexesLive || report.MissingIndexes != 1 || len(report.Shapes) != 1 || report.Shapes[0].Advice.SQL != `CREATE INDEX IF NOT EXISTS "notes_owner_idx" ON "api"."notes" ("owner");` {
		t.Fatalf("report %+v", report)
	}
	if at, err := time.Parse(time.RFC3339Nano, since); err != nil || time.Since(at) < 119*time.Minute || time.Since(at) > 121*time.Minute {
		t.Fatalf("since %q", since)
	}
	for _, bad := range []dataInsightsArgs{{App: "notes-data", Since: "30d"}, {App: "notes-data", Sort: "random"}, {App: "notes-data", Limit: 51}, {App: "Bad Slug"}} {
		if _, err := m.getDataInsights(t.Context(), bad); err == nil {
			t.Fatalf("%+v accepted", bad)
		}
	}
}
