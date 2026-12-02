package main_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// insightsOrder is one ORDER BY entry in the runtime's key order (the shape
// id hashes the JSON, so a map's sorted keys would not match).
type insightsOrder struct {
	Column     string `json:"column"`
	Ascending  bool   `json:"ascending"`
	NullsFirst bool   `json:"nulls_first"`
}

// insightsShape is the runtime's query shape, in its field order.
type insightsShape struct {
	Projection []string            `json:"projection"`
	Filters    []map[string]string `json:"filters"`
	Order      []insightsOrder     `json:"order"`
	Complex    bool                `json:"complex"`
	Limit      bool                `json:"limit"`
	Offset     bool                `json:"offset"`
	Count      string              `json:"count"`
}

func insightsLog(t *testing.T, n int, shape insightsShape, txMS float64) string {
	t.Helper()
	raw, _ := json.Marshal([]any{"GET", "api.orders", "relation", shape})
	sum := sha256.Sum256(raw)
	line, _ := json.Marshal(map[string]any{
		"time": time.Now().UTC().Add(-time.Duration(n) * time.Second).Format(time.RFC3339Nano), "event": "data_api_request", "level": "info",
		"request_id": fmt.Sprintf("00000000-0000-4000-8000-%012d", n), "method": "GET", "route": "rest", "status": 200, "duration_ms": txMS + 2, "outcome": "completed",
		"operation": "api.orders", "operation_kind": "relation", "query_shape_id": hex.EncodeToString(sum[:]), "query_shape": shape,
		"database_timings": map[string]any{"state": "observed", "phases": map[string]any{"transaction": map[string]any{"duration_ms": txMS, "complete": true}}},
	})
	return string(line)
}

type insightsFixture struct {
	logs, indexes string
	indexStatus   int
	secrets       map[string]string
	created       []api.CreateAlertRuleRequest
	deleted       []string
	restarts      int
}

func (f *insightsFixture) serve(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/apps/shop-data/logs":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, f.logs)
		case r.URL.Path == "/v1/apps/shop-data/data-api/mcp/read" && f.indexStatus == http.StatusForbidden:
			api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeDataAPIMCPDisabled, "MCP data tools are off", "turn them on"))
		case r.URL.Path == "/v1/apps/shop-data/data-api/mcp/read":
			var req api.DataAPIMCPRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.Operation != api.DataAPIMCPIndexes {
				t.Errorf("operation %q", req.Operation)
			}
			_ = json.NewEncoder(w).Encode(api.DataAPIMCPResponse{App: "shop-data", Status: f.indexStatus, Body: json.RawMessage(f.indexes)})
		case r.URL.Path == "/v1/notification-channels":
			_ = json.NewEncoder(w).Encode([]api.NotificationChannelResponse{{ID: "ch-1", Name: "ops"}})
		case r.URL.Path == "/v1/apps/shop-data/alerts" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode([]api.AlertRuleResponse{{ID: "old-rule", Name: "data-api-slow-queries"}, {ID: "other", Name: "errors"}})
		case r.URL.Path == "/v1/apps/shop-data/alerts" && r.Method == http.MethodPost:
			var req api.CreateAlertRuleRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.created = append(f.created, req)
			_ = json.NewEncoder(w).Encode(api.AlertRuleResponse{ID: "new-rule", Name: req.Name})
		case strings.HasPrefix(r.URL.Path, "/v1/apps/shop-data/alerts/") && r.Method == http.MethodDelete:
			f.deleted = append(f.deleted, strings.TrimPrefix(r.URL.Path, "/v1/apps/shop-data/alerts/"))
			w.WriteHeader(http.StatusNoContent)
		case strings.HasPrefix(r.URL.Path, "/v1/apps/shop-data/secrets/"):
			key := strings.TrimPrefix(r.URL.Path, "/v1/apps/shop-data/secrets/")
			if r.Method == http.MethodDelete {
				delete(f.secrets, key)
				w.WriteHeader(http.StatusNoContent)
				return
			}
			var body struct {
				Value string `json:"value"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.secrets[key] = body.Value
			_, _ = fmt.Fprint(w, "{}")
		case r.URL.Path == "/v1/apps/shop-data/restart":
			f.restarts++
			_, _ = fmt.Fprint(w, "{}")
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "owner-test-token")
}

var (
	insightsByCustomer = insightsShape{Projection: []string{"*"}, Filters: []map[string]string{{"column": "customer", "operator": "eq"}}, Order: []insightsOrder{{Column: "created_at"}}, Limit: true, Count: "none"}
	insightsByID       = insightsShape{Projection: []string{"*"}, Filters: []map[string]string{{"column": "id", "operator": "eq"}}, Order: []insightsOrder{}, Count: "none"}
	insightsIndexes    = `{"version":1,"truncated":false,"tables":[{"schema":"api","name":"orders","rows":50000,"size_bytes":8388608,"indexes":[{"name":"orders_pkey","method":"btree","unique":true,"primary":true,"partial":false,"columns":["id"]}]}]}`
)

func insightsStream(t *testing.T) string {
	var b strings.Builder
	for i := 1; i <= 20; i++ {
		fmt.Fprintf(&b, "event: log\ndata: %s\n\n", insightsLog(t, i, insightsByCustomer, 80))
	}
	for i := 21; i <= 60; i++ {
		fmt.Fprintf(&b, "event: log\ndata: %s\n\n", insightsLog(t, i, insightsByID, 1))
	}
	b.WriteString("event: end\ndata: {}\n\n")
	return b.String()
}

func TestDataAPIInsightsRanksShapesAndWritesTheMissingIndex(t *testing.T) {
	f := &insightsFixture{logs: insightsStream(t), indexes: insightsIndexes, indexStatus: 200}
	f.serve(t)
	stdout, stderr, restore := main.SwapIO(t)
	defer restore()
	if code := main.Run([]string{"--json", "data-api", "insights", "shop-data", "--since", "1h"}); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr())
	}
	var report struct {
		Indexes        string `json:"indexes"`
		MissingIndexes int    `json:"missing_indexes"`
		Shapes         []struct {
			ShapeID  string `json:"query_shape_id"`
			Requests int    `json:"requests"`
			Advice   *struct {
				SQL       string `json:"sql"`
				CoveredBy string `json:"covered_by"`
			} `json:"advice"`
		} `json:"shapes"`
	}
	if err := json.Unmarshal([]byte(stdout.String()), &report); err != nil {
		t.Fatalf("%v: %s", err, stdout.String())
	}
	if report.Indexes != "live" || report.MissingIndexes != 1 || len(report.Shapes) != 2 || report.Shapes[0].Requests != 20 || report.Shapes[0].Advice == nil ||
		report.Shapes[0].Advice.SQL != `CREATE INDEX IF NOT EXISTS "orders_customer_created_at_idx" ON "api"."orders" ("customer", "created_at");` || report.Shapes[1].Advice != nil {
		t.Fatalf("report %s", stdout.String())
	}
	stdout.Reset()
	if code := main.Run([]string{"data-api", "insights", "shop-data"}); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr())
	}
	prefix := report.Shapes[0].ShapeID[:12]
	for _, want := range []string{"60 requests in 2 shapes; 1 missing indexes.", "GET api.orders  customer eq, order by created_at desc, limit", "p95 80 ms in the database (82 ms overall)", "Missing index: CREATE INDEX", "Write it: gregale data-api insights shop-data --write-migration " + prefix} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("text lacks %q:\n%s", want, stdout.String())
		}
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "sql"), 0o755); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	if code := main.Run([]string{"data-api", "insights", "shop-data", "--write-migration", prefix, "--migrations", dir}); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr())
	}
	files, _ := filepath.Glob(filepath.Join(dir, "sql", "*_index_api_orders.sql"))
	if len(files) != 1 {
		t.Fatalf("migration files %v; %s", files, stdout.String())
	}
	sql, _ := os.ReadFile(files[0])
	if !strings.Contains(string(sql), "SET LOCAL lock_timeout = '5s';\nCREATE INDEX IF NOT EXISTS \"orders_customer_created_at_idx\"") {
		t.Fatalf("migration %s", sql)
	}
	if code := main.Run([]string{"data-api", "insights", "shop-data", "--write-migration", "ffffffff", "--migrations", dir}); code == 0 {
		t.Fatal("an unknown shape wrote a migration")
	}
}

func TestDataAPIInsightsHintsWhenIndexesOrShapesAreMissing(t *testing.T) {
	f := &insightsFixture{logs: insightsStream(t), indexStatus: http.StatusForbidden}
	f.serve(t)
	stdout, stderr, restore := main.SwapIO(t)
	defer restore()
	if code := main.Run([]string{"data-api", "insights", "shop-data"}); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr())
	}
	if !strings.Contains(stdout.String(), "No index advice:") || !strings.Contains(stdout.String(), "--mcp on --mcp-read-only") || strings.Contains(stdout.String(), "Missing index") {
		t.Fatalf("text %s", stdout.String())
	}
	unshaped, _ := json.Marshal(map[string]any{"time": time.Now().UTC().Format(time.RFC3339Nano), "event": "data_api_request", "request_id": "00000000-0000-4000-8000-000000000001",
		"method": "GET", "route": "rest", "status": 200, "duration_ms": 3, "outcome": "completed"})
	f.logs = fmt.Sprintf("event: log\ndata: %s\n\nevent: end\ndata: {}\n\n", unshaped)
	stdout.Reset()
	if code := main.Run([]string{"data-api", "insights", "shop-data"}); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr())
	}
	if !strings.Contains(stdout.String(), "1 requests carry no query shape. Turn shapes on with `gregale data-api configure shop-data --query-shapes on`.") {
		t.Fatalf("text %s", stdout.String())
	}
}

func TestDataAPIInsightsSlowQueryAlert(t *testing.T) {
	f := &insightsFixture{indexStatus: 200, secrets: map[string]string{}}
	f.serve(t)
	stdout, stderr, restore := main.SwapIO(t)
	defer restore()
	if code := main.Run([]string{"data-api", "insights", "shop-data", "--alert-over", "500ms", "--alert-channel", "ops", "--alert-count", "3"}); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr())
	}
	want := api.CreateAlertRuleRequest{Name: "data-api-slow-queries", Metric: api.AlertRuleMetricLogSearchMatches, LogQuery: "q=data_api_slow_query", Comparison: "gte", Threshold: 3, WindowSpec: "15m", ChannelIDs: []string{"ch-1"}}
	if f.secrets["DATA_API_SLOW_QUERY_MS"] != "500" || len(f.created) != 1 || fmt.Sprint(f.created[0]) != fmt.Sprint(want) || strings.Join(f.deleted, ",") != "old-rule" || f.restarts != 1 {
		t.Fatalf("secrets %v created %+v deleted %v restarts %d", f.secrets, f.created, f.deleted, f.restarts)
	}
	if !strings.Contains(stdout.String(), "3 or more requests of at least 500 ms in 15m notify 1 channel(s)") {
		t.Fatalf("text %s", stdout.String())
	}
	if code := main.Run([]string{"data-api", "insights", "shop-data", "--alert-off", "--no-restart"}); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr())
	}
	if _, ok := f.secrets["DATA_API_SLOW_QUERY_MS"]; ok || len(f.created) != 1 || f.restarts != 1 {
		t.Fatalf("alert off kept state: %v %+v %d", f.secrets, f.created, f.restarts)
	}
	for _, bad := range [][]string{{"--alert-over", "500ms"}, {"--alert-over", "5ms", "--alert-channel", "ops"}, {"--alert-off", "--alert-over", "1s"}, {"--alert-window", "2h", "--alert-off"}, {"--sort", "random"}} {
		if code := main.Run(append([]string{"data-api", "insights", "shop-data"}, bad...)); code == 0 {
			t.Fatalf("%v accepted", bad)
		}
	}
}
