package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/onebox-faas/faas/pkg/api"
)

func decodeTaskSQLLines(t *testing.T, out []byte) []api.PostgresTaskSQLResult {
	t.Helper()
	var results []api.PostgresTaskSQLResult
	scanner := bufio.NewScanner(bytes.NewReader(out))
	scanner.Buffer(nil, 1<<20)
	for scanner.Scan() {
		var result api.PostgresTaskSQLResult
		if err := json.Unmarshal(scanner.Bytes(), &result); err != nil {
			t.Fatalf("line %q: %v", scanner.Text(), err)
		}
		results = append(results, result)
	}
	return results
}

func TestTaskSQLOutputLines(t *testing.T) {
	var buf bytes.Buffer
	out := newTaskSQLOutput(&buf, 2, 1<<20)
	out.begin(nil)
	out.end("CREATE TABLE")
	out.begin([]pgconn.FieldDescription{{Name: "id", DataTypeOID: 23}, {Name: "body", DataTypeOID: 25}})
	out.row([][]byte{[]byte("1"), []byte("first \"note\"")})
	out.row([][]byte{[]byte("2"), nil})
	out.row([][]byte{[]byte("3"), []byte("dropped")})
	out.end("SELECT 3")

	results := decodeTaskSQLLines(t, buf.Bytes())
	if len(results) != 2 {
		t.Fatalf("lines = %d, want 2:\n%s", len(results), buf.String())
	}
	if ddl := results[0]; ddl.Command != "CREATE TABLE" || ddl.Columns == nil || len(ddl.Columns) != 0 || ddl.Rows == nil || ddl.Truncated {
		t.Fatalf("DDL line = %+v, want empty columns and rows", ddl)
	}
	if !strings.Contains(buf.String(), `"columns":[],"rows":[]`) {
		t.Fatalf("empty result must print [] not null:\n%s", buf.String())
	}
	sel := results[1]
	if sel.Command != "SELECT 3" || !sel.Truncated || len(sel.Rows) != 2 || sel.Columns[1] != (api.PostgresTaskSQLColumn{Name: "body", TypeOID: 25}) {
		t.Fatalf("SELECT line = %+v", sel)
	}
	if *sel.Rows[0][1] != `first "note"` || sel.Rows[1][1] != nil {
		t.Fatalf("rows = %v, want the text value and a NULL", sel.Rows)
	}
}

// TestTaskSQLOutputByteBudget: once a row does not fit the byte budget, no
// later row is kept, in that result or any after it, but every command tag
// still prints and the output stays within the budget plus line headers.
func TestTaskSQLOutputByteBudget(t *testing.T) {
	var buf bytes.Buffer
	const budget = 200
	out := newTaskSQLOutput(&buf, 1000, budget)
	field := []pgconn.FieldDescription{{Name: "v", DataTypeOID: 25}}
	out.begin(field)
	for range 10 {
		out.row([][]byte{[]byte(strings.Repeat("x", 40))})
	}
	out.end("SELECT 10")
	out.begin(field)
	out.row([][]byte{[]byte("y")})
	out.end("SELECT 1")

	results := decodeTaskSQLLines(t, buf.Bytes())
	if len(results) != 2 || results[0].Command != "SELECT 10" || results[1].Command != "SELECT 1" {
		t.Fatalf("results = %+v", results)
	}
	if !results[0].Truncated || len(results[0].Rows) == 0 || len(results[0].Rows) >= 10 {
		t.Fatalf("first result kept %d rows, truncated %v", len(results[0].Rows), results[0].Truncated)
	}
	if !results[1].Truncated || len(results[1].Rows) != 0 {
		t.Fatalf("a result after the budget ran out kept rows: %+v", results[1])
	}
	rowBytes := 0
	for _, row := range results[0].Rows {
		encoded, _ := json.Marshal(row)
		rowBytes += len(encoded) + 1
	}
	if rowBytes > budget {
		t.Fatalf("kept %d row bytes, over the %d budget", rowBytes, budget)
	}
}

func TestTaskSQLOutputIgnoresRowsWithoutAResult(t *testing.T) {
	var buf bytes.Buffer
	out := newTaskSQLOutput(&buf, 10, 1<<10)
	out.row([][]byte{[]byte("orphan")})
	out.end("SELECT 1")
	if buf.Len() != 0 {
		t.Fatalf("printed %q without a begun result", buf.String())
	}
}
