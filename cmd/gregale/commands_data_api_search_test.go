package main_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
)

// The rendered migration was run on PostgreSQL 16 with pgvector 0.8.0: rerun
// idempotent, matches filtered by RLS and nearest first, rows without an
// embedding skipped, match_count capped, a wrong dimension refused, the HNSW
// index used, and a database without pgvector told how to enable it.
func TestDataAPISearchAddRendersAnRLSSafeMatchFunction(t *testing.T) {
	main.ResetJSONOut(t)
	out, restore := main.CaptureStdout(t)
	defer restore()
	if code := main.CmdDataAPI([]string{"search", "add", "api.docs", "--dimensions", "1536", "--distance", "l2", "--print"}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	sql := out.String()
	for _, want := range []string{
		`rel regclass := '"api"."docs"'::regclass;`,
		`RAISE EXCEPTION 'pgvector is not enabled on this database; run gregale postgres extensions enable DATABASE vector on native PostgreSQL, or put CREATE EXTENSION IF NOT EXISTS vector in an earlier migration';`,
		`EXECUTE format('ALTER TABLE %s ADD COLUMN IF NOT EXISTS %I %I.vector(1536)', rel, 'embedding', ext);`,
		`USING hnsw (%I %I.vector_l2_ops)', 'docs_embedding_hnsw', rel, 'embedding', ext);`,
		`CREATE OR REPLACE FUNCTION "api"."match_docs"(query_embedding double precision[], match_count integer DEFAULT 10)`,
		`RETURNS SETOF "api"."docs" LANGUAGE sql STABLE SECURITY INVOKER`,
		`SET search_path = pg_catalog SET hnsw.iterative_scan = strict_order`,
		`ORDER BY "embedding" OPERATOR(%1$I.<->) query_embedding::%1$I.vector(1536)`,
		`LIMIT least(greatest(coalesce(match_count, 10), 1), 100)`,
		`REVOKE ALL ON FUNCTION "api"."match_docs"(double precision[], integer) FROM PUBLIC;`,
		`COMMENT ON FUNCTION "api"."match_docs"(double precision[], integer) IS '@gregale:rpc';`,
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("migration lacks %q:\n%s", want, sql)
		}
	}
	if strings.Contains(sql, "SECURITY DEFINER") || strings.Contains(strings.ReplaceAll(sql, main.DataAPIPgvectorHint, ""), "CREATE EXTENSION") {
		t.Fatalf("migration must run as the caller and leave enabling pgvector to the owner:\n%s", sql)
	}
}

func TestDataAPISearchAddWritesTheNextMigration(t *testing.T) {
	main.ResetJSONOut(t)
	dir := t.TempDir()
	t.Chdir(dir)
	sqlDir := filepath.Join(dir, "migrations", "sql")
	if err := os.MkdirAll(sqlDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sqlDir, "0004_docs.sql"), []byte("SELECT 1;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, restore := main.CaptureStdout(t)
	defer restore()
	if code := main.CmdDataAPI([]string{"search", "add", "api.docs", "--dimensions", "8", "--embedding", "vec", "--function", "nearest_docs"}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	written, err := os.ReadFile(filepath.Join(sqlDir, "0005_search_docs.sql"))
	if err != nil || !strings.Contains(string(written), `"api"."nearest_docs"(query_embedding double precision[]`) || !strings.Contains(string(written), `'vec'`) {
		t.Fatalf("migration not written: %v\n%s", err, written)
	}
}

func TestDataAPISearchAddRejectsUnsafeInput(t *testing.T) {
	main.ResetJSONOut(t)
	_, restore := main.CaptureStdout(t)
	defer restore()
	for _, args := range [][]string{
		{"api.docs"},
		{"api.docs", "--dimensions", "0"},
		{"api.docs", "--dimensions", "2001"},
		{"docs", "--dimensions", "8"},
		{"public.docs", "--dimensions", "8"},
		{`api.docs"; DROP TABLE x; --`, "--dimensions", "8"},
		{"api.docs", "--dimensions", "8", "--embedding", "Vec"},
		{"api.docs", "--dimensions", "8", "--distance", "hamming"},
		{"api.docs", "--dimensions", "8", "--function", "_hidden"},
		{"api.a", "api.b", "--dimensions", "8"},
	} {
		if code := main.CmdDataAPI(append([]string{"search", "add", "--print"}, args...)); code == 0 {
			t.Fatalf("accepted %v", args)
		}
	}
}
