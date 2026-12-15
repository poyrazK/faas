package lockrisk

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestIsStandaloneIndex(t *testing.T) {
	for _, tc := range []struct {
		sql  string
		want bool
	}{
		{"-- Index existing table\nCREATE INDEX idx ON orders (id);", true},
		{"CREATE INDEX CONCURRENTLY idx ON orders (id)", false},
		{"CREATE INDEX IF NOT EXISTS idx ON orders (id)", false},
		{"CREATE INDEX idx ON orders ((id + 1))", false},
		{"CREATE INDEX idx ON orders (id) WHERE id IS NOT NULL", false},
		{"CREATE INDEX idx ON orders (id); SELECT 1", false},
	} {
		if got := IsStandaloneIndex(tc.sql); got != tc.want {
			t.Errorf("IsStandaloneIndex(%q) = %t, want %t", tc.sql, got, tc.want)
		}
	}
}

func TestAnalyzeReportsStatementLocations(t *testing.T) {
	const sql = `-- café, CREATE INDEX example

/* first
   /* nested */ comment */
CREATE INDEX lookup ON "Sales"."Order Items" (customer_id);
-- Between statements.
ALTER TABLE "Sales"."Order Items"
    ALTER COLUMN customer_id TYPE bigint,
    ALTER COLUMN cart_id TYPE bigint;
CREATE INDEX CONCURRENTLY online ON "Sales"."Order Items" (cart_id);
`
	const path = "apps/checkout/migrations/003.sql"
	got := Analyze(path, sql)
	if len(got) != 2 {
		t.Fatalf("unexpected findings: %+v", got)
	}
	for i, want := range []struct {
		code string
		line int
	}{
		{"index_build_blocks_writes", 5},
		{"column_type_change_may_rewrite", 7},
	} {
		if got[i].Code != want.code || got[i].Line != want.line || got[i].Path != path ||
			got[i].Schema != "Sales" || got[i].Table != "Order Items" || got[i].NextAction == "" {
			t.Fatalf("finding %d = %+v, want %s at line %d", i, got[i], want.code, want.line)
		}
	}
}

func TestAnalyzeTreatsOnlyKnownCreationsAsNew(t *testing.T) {
	for _, tc := range []struct {
		name string
		sql  string
		want int
	}{
		{"new table and index", "CREATE TABLE orders (id int); CREATE INDEX orders_id ON orders (id);", 0},
		{"type change on new table", "CREATE TABLE orders (id int); ALTER TABLE orders ALTER COLUMN id TYPE bigint;", 0},
		{"conditional create", "CREATE TABLE IF NOT EXISTS orders (id int); CREATE INDEX orders_id ON orders (id);", 1},
		{"different schema", "CREATE TABLE test.orders (id int); CREATE INDEX orders_id ON live.orders (id);", 1},
		{"search path changed", "CREATE TABLE orders (id int); SET search_path TO other; CREATE INDEX orders_id ON orders (id);", 1},
		{"additional nullable column", "ALTER TABLE orders ADD COLUMN note text;", 0},
		{"transaction boundary", "BEGIN; CREATE TABLE orders (id int); ROLLBACK; CREATE INDEX orders_id ON orders (id);", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Analyze("migrations/003.sql", tc.sql); len(got) != tc.want {
				t.Fatalf("got %+v, want %d findings", got, tc.want)
			}
		})
	}
}

func TestAnalyzeUnavailableDoesNotExposeSQL(t *testing.T) {
	got := Analyze("migrations/003.sql", "-- café\nSELECT 1;\nTHIS_IS_PRIVATE_SQL;")
	if len(got) != 1 || got[0].Code != "migration_lock_analysis_unavailable" || got[0].Line != 3 || got[0].NextAction == "" {
		t.Fatalf("unexpected parse warning: %+v", got)
	}
	raw, err := json.Marshal(got)
	if err != nil || strings.Contains(string(raw), "THIS_IS_PRIVATE_SQL") {
		t.Fatalf("SQL escaped the advisory: %s (%v)", raw, err)
	}
}

func TestSuggestConcurrentIndex(t *testing.T) {
	const sql = "-- INDEX in a comment\nCREATE\n INDEX \"By ID\" ON \"Sales\".\"Order Records\" (id);\n"
	got, ok := SuggestConcurrentIndex(sql)
	if !ok || got.SQL != strings.Replace(sql, "\n INDEX ", "\n INDEX CONCURRENTLY ", 1) ||
		got.Line != 2 || got.Schema != "Sales" || got.Table != "Order Records" {
		t.Fatalf("unexpected quoted index draft: %+v, %v", got, ok)
	}
	for _, sql := range []string{
		"CREATE UNIQUE INDEX idx ON orders(id)",
		"CREATE INDEX ON orders(id)",
		"CREATE INDEX CONCURRENTLY idx ON orders(id)",
		"CREATE INDEX IF NOT EXISTS idx ON orders(id)",
		"CREATE INDEX idx ON orders(id) WHERE id > 0",
		"CREATE INDEX idx ON orders((id + 1))",
		"CREATE INDEX idx ON orders(id) INCLUDE (quantity)",
		"BEGIN; CREATE INDEX idx ON orders(id); COMMIT;",
		"CREATE INDEX idx ON orders(id); SELECT 1;",
	} {
		if result, ok := SuggestConcurrentIndex(sql); ok {
			t.Errorf("unexpected rewrite for %q: %+v", sql, result)
		}
	}
}
