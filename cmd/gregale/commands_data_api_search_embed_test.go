package main_test

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
)

// The rendered migration was run on PostgreSQL 16 with pgvector 0.8.0:
// rerun idempotent, existing rows queued, source edits queued and other
// edits not, a row changed after its claim kept its old vector, rows with
// their own vector skipped, users refused by every embedder function, text
// search answered only for the header bound to its query, and the HNSW
// index used with the query function.
func TestDataAPISearchEmbedWithRendersTheQueueAndATextSearchFunction(t *testing.T) {
	main.ResetJSONOut(t)
	out, restore := main.CaptureStdout(t)
	defer restore()
	if code := main.CmdDataAPI([]string{"search", "add", "api.docs", "--embed-with", "text-embedding-3-small", "--source", "title,body", "--print"}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	sql := out.String()
	for _, want := range []string{
		"SET LOCAL lock_timeout = '5s';",
		"CREATE TABLE IF NOT EXISTS api.gregale_embed_jobs (",
		"CREATE OR REPLACE FUNCTION api.gregale_embed_claim(relay text, max_jobs integer, lease_ms integer)",
		"CREATE OR REPLACE FUNCTION api.gregale_embed_query(model text, query text)",
		`VALUES ('docs', 'embedding', '{title,body}', 'text-embedding-3-small', 1536, 'match_docs', NULL)`,
		`hybrid_function = coalesce(EXCLUDED.hybrid_function, "api".gregale_embed_targets.hybrid_function);`,
		`ADD COLUMN IF NOT EXISTS %I %I.vector(1536)', rel, 'embedding', ext);`,
		`CREATE TRIGGER gregale_embed_insert AFTER INSERT ON %s FOR EACH ROW WHEN (NEW."embedding" IS NULL)`,
		`AFTER UPDATE OF "title", "body" ON %s FOR EACH ROW WHEN (OLD."title" IS DISTINCT FROM NEW."title" OR OLD."body" IS DISTINCT FROM NEW."body")`,
		`INSERT INTO "api".gregale_embed_jobs (relation_name, row_key) SELECT %L, jsonb_build_object(%s) FROM %s t WHERE t.%I IS NULL`,
		`DROP FUNCTION IF EXISTS "api"."match_docs"(double precision[], integer);`,
		`"api"."match_docs"(query text DEFAULT NULL, query_embedding double precision[] DEFAULT NULL, match_count integer DEFAULT 10)`,
		`coalesce(query_embedding, "api".gregale_embed_query('text-embedding-3-small', query))::%1$I.vector(1536)`,
		`COMMENT ON FUNCTION "api"."match_docs"(text, double precision[], integer) IS '@gregale:rpc';`,
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("migration lacks %q:\n%s", want, sql)
		}
	}
	if strings.Contains(sql, "{{schema}}") || strings.Contains(strings.ReplaceAll(sql, main.DataAPIPgvectorHint, ""), "CREATE EXTENSION") {
		t.Fatalf("migration must name the schema and leave enabling pgvector to the owner:\n%s", sql)
	}
}

func TestDataAPISearchEmbedWithNeedsAModelLengthAndSourceColumns(t *testing.T) {
	main.ResetJSONOut(t)
	out, restore := main.CaptureStdout(t)
	defer restore()
	if code := main.CmdDataAPI([]string{"search", "add", "api.docs", "--embed-with", "nomic-embed-text", "--dimensions", "768", "--source", "body", "--print"}); code != 0 {
		t.Fatalf("a model with --dimensions: exit %d", code)
	}
	if !strings.Contains(out.String(), `'nomic-embed-text', 768, 'match_docs'`) {
		t.Fatalf("dimensions not used:\n%s", out.String())
	}
	for _, args := range [][]string{
		{"--embed-with", "nomic-embed-text", "--source", "body"},
		{"--embed-with", "text-embedding-3-small"},
		{"--embed-with", "text-embedding-3-small", "--source", "Body"},
		{"--embed-with", "text-embedding-3-small", "--source", "body,body"},
		{"--embed-with", "text-embedding-3-small", "--source", "embedding"},
		{"--embed-with", "text-embedding-3-small", "--source", "body,"},
		{"--embed-with", "bad model", "--source", "body"},
		{"--embed-with", "m'odel", "--source", "body", "--dimensions", "8"},
		{"--source", "body", "--dimensions", "8"},
	} {
		if code := main.CmdDataAPI(append([]string{"search", "add", "api.docs", "--print"}, args...)); code == 0 {
			t.Fatalf("accepted %v", args)
		}
	}
}
