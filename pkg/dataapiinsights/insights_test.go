package dataapiinsights_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/dataapiinsights"
)

func shapeID(t *testing.T, method, operation, kind string, shape dataapiinsights.Shape) string {
	t.Helper()
	raw, err := json.Marshal([]any{method, operation, kind, shape})
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func logLine(t *testing.T, n int, operation string, shape dataapiinsights.Shape, totalMS, txMS float64) string {
	t.Helper()
	record := map[string]any{
		"time": time.Date(2026, 11, 30, 10, 0, n, 0, time.UTC).Format(time.RFC3339Nano), "level": "info", "event": "data_api_request",
		"request_id": fmt.Sprintf("00000000-0000-4000-8000-%012d", n), "method": "GET", "route": "rest", "status": 200, "duration_ms": totalMS, "outcome": "completed",
		"operation": operation, "operation_kind": "relation", "query_shape_id": shapeID(t, "GET", operation, "relation", shape), "query_shape": shape,
		"schema_fingerprint": strings.Repeat("a", 64),
	}
	if txMS >= 0 {
		record["database_timings"] = map[string]any{"version": 1, "source": "engine_server_timing", "state": "observed", "sql_execution": "unknown", "pool_wait": "unknown",
			"phases": map[string]any{"transaction": map[string]any{"duration_ms": txMS, "complete": true}}}
	}
	raw, _ := json.Marshal(record)
	return string(raw)
}

var (
	byCustomer = dataapiinsights.Shape{Projection: []string{"*"}, Filters: []dataapiinsights.Filter{{Column: "customer", Operator: "eq"}}, Order: []dataapiinsights.Order{{Column: "created_at"}}, Count: "none", Limit: true}
	byID       = dataapiinsights.Shape{Projection: []string{"*"}, Filters: []dataapiinsights.Filter{{Column: "id", Operator: "eq"}}, Order: []dataapiinsights.Order{}, Count: "none"}
)

func TestCollectorRanksShapesByDatabaseTime(t *testing.T) {
	var stream strings.Builder
	for i := 1; i <= 20; i++ {
		fmt.Fprintf(&stream, "event: log\ndata: %s\n\n", logLine(t, i, "api.orders", byCustomer, 90, 80))
	}
	for i := 21; i <= 60; i++ {
		fmt.Fprintf(&stream, "event: log\ndata: %s\n\n", logLine(t, i, "api.orders", byID, 3, 1))
	}
	// A wrapped envelope, a duplicate, a forged shape and noise.
	wrapped, _ := json.Marshal(map[string]string{"line": logLine(t, 61, "api.orders", byID, 3, -1)})
	forged := strings.Replace(logLine(t, 62, "api.orders", byID, 3, 1), `"column":"id"`, `"column":"secret_column"`, 1)
	fmt.Fprintf(&stream, "data: %s\n\ndata: %s\n\ndata: %s\n\ndata: not json\n\nevent: end\ndata: {}\n\n", wrapped, logLine(t, 1, "api.orders", byCustomer, 90, 80), forged)

	c := dataapiinsights.NewCollector(time.Time{})
	if partial := dataapiinsights.Read(context.Background(), strings.NewReader(stream.String()), true, c.Observe); partial != "" {
		t.Fatalf("partial %q", partial)
	}
	shapes := c.Shapes(dataapiinsights.SortTime)
	if len(shapes) != 2 || c.Shaped != 61 {
		t.Fatalf("%d shapes, %d shaped: %+v", len(shapes), c.Shaped, shapes)
	}
	slow := shapes[0]
	if slow.Shape.Filters[0].Column != "customer" || slow.Requests != 20 || slow.TotalMS != 1600 || *slow.DatabaseMS.P95 != 80 || *slow.LatencyMS.P95 != 90 || len(slow.SampleRequestIDs) != 3 {
		t.Fatalf("slowest shape %+v", slow)
	}
	if fast := shapes[1]; fast.Requests != 41 || fast.DatabaseObserved != 40 {
		t.Fatalf("by id %+v", fast)
	}
	if byRequests := c.Shapes(dataapiinsights.SortRequests); byRequests[0].ShapeID != shapes[1].ShapeID {
		t.Fatal("requests sort")
	}
}

func TestCompareShowsChangeSinceTheLastDeploy(t *testing.T) {
	before, after := dataapiinsights.NewCollector(time.Time{}), dataapiinsights.NewCollector(time.Time{})
	for i := 1; i <= 10; i++ {
		before.Observe(logLine(t, i, "api.orders", byCustomer, 30, 20))
		after.Observe(logLine(t, 100+i, "api.orders", byCustomer, 60, 50))
		after.Observe(logLine(t, 200+i, "api.orders", byID, 3, 1))
	}
	current := after.Shapes(dataapiinsights.SortTime)
	dataapiinsights.Compare(current, before.Shapes(dataapiinsights.SortTime))
	if current[0].Previous == nil || current[0].ChangePercent == nil || *current[0].ChangePercent != 150 {
		t.Fatalf("change %+v", current[0])
	}
	if current[1].Previous != nil || current[1].ChangePercent != nil {
		t.Fatal("a new shape has no previous figures")
	}
}

func TestAdviseSuggestsOnlyMissingIndexes(t *testing.T) {
	orders := dataapiinsights.Table{Schema: "api", Name: "orders", Rows: 50000, SizeBytes: 8 << 20, Indexes: []dataapiinsights.Index{
		{Name: "orders_pkey", Method: "btree", Columns: []string{"id"}, Unique: true, Primary: true},
		{Name: "orders_status_partial", Method: "btree", Columns: []string{"customer"}, Partial: true},
	}}
	inventory := dataapiinsights.Inventory{Version: 1, Tables: []dataapiinsights.Table{orders}}
	stats := func(shape dataapiinsights.Shape) dataapiinsights.ShapeStats {
		return dataapiinsights.ShapeStats{Operation: "api.orders", Kind: "relation", Shape: shape}
	}
	advice := dataapiinsights.Advise(stats(byCustomer), inventory)
	if !advice.Missing() || advice.SQL != `CREATE INDEX IF NOT EXISTS "orders_customer_created_at_idx" ON "api"."orders" ("customer", "created_at");` || advice.Warning != "" {
		t.Fatalf("advice %+v", advice)
	}
	if a := dataapiinsights.Advise(stats(byID), inventory); a.Missing() || a.CoveredBy != "orders_pkey" {
		t.Fatalf("primary key: %+v", a)
	}
	ranged := dataapiinsights.Shape{Filters: []dataapiinsights.Filter{{Column: "status", Operator: "eq"}, {Column: "total", Operator: "gte"}, {Column: "status", Operator: "in"}}, Order: []dataapiinsights.Order{{Column: "created_at"}}}
	if a := dataapiinsights.Advise(stats(ranged), inventory); strings.Join(a.Columns, ",") != "status,total" {
		t.Fatalf("equality then one range: %+v", a)
	}
	tags := dataapiinsights.Shape{Filters: []dataapiinsights.Filter{{Column: "tags", Operator: "cs"}}}
	if a := dataapiinsights.Advise(stats(tags), inventory); a.Method != "gin" || !strings.Contains(a.SQL, `USING gin ("tags")`) {
		t.Fatalf("containment: %+v", a)
	}
	text := dataapiinsights.Shape{Filters: []dataapiinsights.Filter{{Column: "title", Operator: "ilike"}}}
	if a := dataapiinsights.Advise(stats(text), inventory); a.Missing() || !strings.Contains(a.Note, "search add --text") {
		t.Fatalf("text: %+v", a)
	}
	negated := dataapiinsights.Shape{Filters: []dataapiinsights.Filter{{Column: "status", Operator: "not.eq"}}}
	if a := dataapiinsights.Advise(stats(negated), inventory); a != nil {
		t.Fatalf("negated filters get no advice: %+v", a)
	}
	small := inventory
	small.Tables = []dataapiinsights.Table{{Schema: "api", Name: "orders", Rows: 200}}
	if a := dataapiinsights.Advise(stats(byCustomer), small); a.Missing() || !strings.Contains(a.Note, "200 rows") {
		t.Fatalf("small table: %+v", a)
	}
	big := inventory
	big.Tables = []dataapiinsights.Table{{Schema: "api", Name: "orders", Rows: 9e7, SizeBytes: 3 << 30}}
	if a := dataapiinsights.Advise(stats(byCustomer), big); !strings.Contains(a.Warning, "3.0 GiB") {
		t.Fatalf("large table: %+v", a)
	}
	if dataapiinsights.Advise(dataapiinsights.ShapeStats{Operation: "api.search", Kind: "rpc"}, inventory) != nil || dataapiinsights.Advise(dataapiinsights.ShapeStats{Operation: "api.gone", Kind: "relation", Shape: byID}, inventory) != nil {
		t.Fatal("functions and unknown tables get no advice")
	}
	long := dataapiinsights.Shape{Filters: []dataapiinsights.Filter{{Column: strings.Repeat("c", 40), Operator: "eq"}, {Column: strings.Repeat("d", 40), Operator: "eq"}}}
	if a := dataapiinsights.Advise(stats(long), inventory); len(a.Name) != 63 {
		t.Fatalf("index name %q", a.Name)
	}
	migration := dataapiinsights.Migration(*advice, "gregale data-api insights shop-data --write-migration abc")
	if !strings.Contains(migration, "SET LOCAL lock_timeout = '5s';\nCREATE INDEX IF NOT EXISTS") {
		t.Fatalf("migration %s", migration)
	}
}

// The runtime writes a catalog name that contains a sealed setting value as
// JSON escapes, so guest-init's log redaction cannot mask it; it parses the same.
func TestParseLineReadsEscapedOperation(t *testing.T) {
	line := strings.Replace(logLine(t, 1, "api.orders", byID, 3, 1), `"api.orders"`, `"api\u002eorders"`, 1)
	wrapped, _ := json.Marshal(map[string]string{"line": line})
	every := strings.Replace(logLine(t, 3, "api.orders", byID, 3, 1), `"api.orders"`, `"\u0061\u0070\u0069\u002e\u006f\u0072\u0064\u0065\u0072\u0073"`, 1)
	for _, content := range []string{line, string(wrapped), every} {
		record, ok, unshaped := dataapiinsights.ParseLine(content)
		if !ok || unshaped || record.Operation != "api.orders" {
			t.Fatalf("ParseLine(%s) = %+v, %v, %v", content, record, ok, unshaped)
		}
	}
	redacted := strings.Replace(logLine(t, 2, "api.orders", byID, 3, 1), `"api.orders"`, `"[REDACTED:DATA_API_PUBLIC_READ]"`, 1)
	if _, ok, _ := dataapiinsights.ParseLine(redacted); ok {
		t.Fatal("a masked operation parsed")
	}
}
