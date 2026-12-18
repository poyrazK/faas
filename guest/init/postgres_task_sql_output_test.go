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

// TestTaskSQLOutputByteBudget: once a row would eat into the header share of
// the limit, no later row is kept, in that result or any after it, but every
// command tag still prints and the output stays within the limit.
func TestTaskSQLOutputByteBudget(t *testing.T) {
	var buf bytes.Buffer
	const limit = taskSQLMarkerReserve + 2*taskSQLMinHeaderReserve
	out := newTaskSQLOutput(&buf, 1000, limit)
	field := []pgconn.FieldDescription{{Name: "v", DataTypeOID: 25}}
	out.begin(field)
	for range 200 {
		out.row([][]byte{[]byte(strings.Repeat("x", 40))})
	}
	out.end("SELECT 200")
	out.begin(field)
	out.row([][]byte{[]byte("y")})
	out.end("SELECT 1")

	results := decodeTaskSQLLines(t, buf.Bytes())
	if len(results) != 2 || results[0].Command != "SELECT 200" || results[1].Command != "SELECT 1" {
		t.Fatalf("results = %+v", results)
	}
	if !results[0].Truncated || len(results[0].Rows) == 0 || len(results[0].Rows) >= 200 {
		t.Fatalf("first result kept %d rows, truncated %v", len(results[0].Rows), results[0].Truncated)
	}
	if !results[1].Truncated || len(results[1].Rows) != 0 {
		t.Fatalf("a result after rows ran out kept rows: %+v", results[1])
	}
	if buf.Len() > limit {
		t.Fatalf("printed %d bytes, over the %d limit", buf.Len(), limit)
	}
}

// TestTaskSQLOutputHardLimit: results without rows still stop at the limit,
// with one last marker line and nothing after it.
func TestTaskSQLOutputHardLimit(t *testing.T) {
	var buf bytes.Buffer
	const limit = taskSQLMarkerReserve + taskSQLMinHeaderReserve + 100
	out := newTaskSQLOutput(&buf, 10, limit)
	wide := []pgconn.FieldDescription{{Name: strings.Repeat("c", 500), DataTypeOID: 25}}
	for range 50 {
		out.begin(wide)
		out.end("SELECT 0")
	}
	if buf.Len() > limit {
		t.Fatalf("printed %d bytes, over the %d limit", buf.Len(), limit)
	}
	results := decodeTaskSQLLines(t, buf.Bytes())
	if len(results) < 2 || len(results) >= 50 {
		t.Fatalf("printed %d lines, want some results then the marker", len(results))
	}
	for _, result := range results[:len(results)-1] {
		if result.Command != "SELECT 0" {
			t.Fatalf("result before the marker = %+v", result)
		}
	}
	marker := results[len(results)-1]
	if marker.Command != "" || len(marker.Columns) != 0 || len(marker.Rows) != 0 || !marker.Truncated {
		t.Fatalf("last line = %+v, want the truncation marker", marker)
	}
}

func TestTaskSQLOutputNonUTF8(t *testing.T) {
	var buf bytes.Buffer
	out := newTaskSQLOutput(&buf, 10, 1<<20)
	out.begin([]pgconn.FieldDescription{{Name: "v", DataTypeOID: 25}})
	out.row([][]byte{[]byte("café")})
	out.end("SELECT 1")
	out.begin([]pgconn.FieldDescription{{Name: "v", DataTypeOID: 25}})
	out.row([][]byte{{0xff, 'a'}})
	out.end("SELECT 1")

	results := decodeTaskSQLLines(t, buf.Bytes())
	if len(results) != 2 || results[0].NonUTF8 || *results[0].Rows[0][0] != "café" {
		t.Fatalf("valid UTF-8 result = %+v", results[0])
	}
	if !results[1].NonUTF8 || *results[1].Rows[0][0] != `\xff61` {
		t.Fatalf("invalid UTF-8 result = %+v, want hex and non_utf8", results[1])
	}
	if strings.Count(buf.String(), "non_utf8") != 1 {
		t.Fatalf("non_utf8 must print only when set:\n%s", buf.String())
	}
}

func TestTaskSQLNoticesLimit(t *testing.T) {
	var buf bytes.Buffer
	notices := newTaskSQLNotices(&buf, 40)
	for range 10 {
		notices.notice("NOTICE", "row 1 done")
	}
	got := buf.String()
	if strings.Count(got, "NOTICE: row 1 done\n") != 2 || strings.Count(got, "further notices dropped") != 1 {
		t.Fatalf("notices = %q, want two notices then one dropped line", got)
	}
	if !strings.HasSuffix(got, "40-byte limit\n") {
		t.Fatalf("notices = %q, want the dropped line last", got)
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
