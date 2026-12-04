// adr: 20261129190000 — data-api search add --text writes full-text search,
// and --hybrid a function merging keyword and vector rankings.
package main_test

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
)

func renderSearch(t *testing.T, args ...string) (string, int) {
	t.Helper()
	main.ResetJSONOut(t)
	out, restore := main.CaptureStdout(t)
	defer restore()
	code := main.CmdDataAPI(append([]string{"search", "add"}, append(args, "--print")...))
	return out.String(), code
}

// The rendered migrations were run on PostgreSQL 16 with pgvector 0.8.0:
// rerun idempotent, RLS-filtered and stemmed keyword matches, phrases and
// -word, the GIN and HNSW indexes used, hybrid answered only with the
// gateway's query header, and a column search did not add refused.
func TestDataAPISearchTextRendersAGeneratedColumnIndexAndFunction(t *testing.T) {
	sql, code := renderSearch(t, "api.notes", "--text", "title,body,tags,extra")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	for _, want := range []string{
		"SET LOCAL lock_timeout = '5s';",
		`ALTER TABLE "api"."notes" ADD COLUMN "search_text" tsvector GENERATED ALWAYS AS (`,
		`setweight(to_tsvector('english'::regconfig, coalesce("title"::text, '')), 'A')`,
		`setweight(to_tsvector('english'::regconfig, coalesce("body"::text, '')), 'B')`,
		`setweight(to_tsvector('english'::regconfig, coalesce("tags"::text, '')), 'C')`,
		`setweight(to_tsvector('english'::regconfig, coalesce("extra"::text, '')), 'D')`,
		`already has a column search_text that search did not add; pass --text-column NAME`,
		`CREATE INDEX IF NOT EXISTS "notes_search_text_gin" ON "api"."notes" USING gin ("search_text");`,
		`CREATE OR REPLACE FUNCTION "api"."search_notes"(query text, match_count integer DEFAULT 10)`,
		`LANGUAGE sql STABLE SECURITY INVOKER SET search_path = pg_catalog`,
		`WHERE t."search_text" @@ websearch_to_tsquery('english'::regconfig, query)`,
		`ORDER BY ts_rank_cd(t."search_text", websearch_to_tsquery('english'::regconfig, query)) DESC`,
		`COMMENT ON FUNCTION "api"."search_notes"(text, integer) IS '@gregale:rpc';`,
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("migration lacks %q:\n%s", want, sql)
		}
	}
	if strings.Contains(sql, "pg_extension") || strings.Contains(sql, "hnsw") || strings.Contains(sql, "gregale_embed") {
		t.Fatalf("keyword-only search needs no pgvector or embedding queue:\n%s", sql)
	}
	german, _ := renderSearch(t, "api.notes", "--text", "body", "--language", "german", "--text-column", "fts")
	if !strings.Contains(german, `to_tsvector('german'::regconfig, coalesce("body"::text, ''))`) || !strings.Contains(german, `ADD COLUMN "fts" tsvector`) {
		t.Fatalf("--language and --text-column:\n%s", german)
	}
}

func TestDataAPISearchHybridFusesKeywordAndVectorRankings(t *testing.T) {
	sql, code := renderSearch(t, "api.docs", "--embed-with", "text-embedding-3-small", "--source", "title,body", "--text", "title,body", "--hybrid")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS api.gregale_embed_jobs (",
		`"api"."match_docs"(query text DEFAULT NULL`,
		`"api"."search_docs"(query text, match_count integer DEFAULT 10)`,
		`VALUES ('docs', 'embedding', '{title,body}', 'text-embedding-3-small', 1536, 'match_docs', 'hybrid_search_docs')`,
		`CREATE OR REPLACE FUNCTION "api"."hybrid_search_docs"(query text, match_count integer DEFAULT 10)`,
		`"api".gregale_embed_query('text-embedding-3-small', query)::%1$I.vector(1536) AS v)`,
		`WHERE t."search_text" @@ (SELECT tsq FROM q) ORDER BY rank DESC LIMIT 3 * least(greatest(coalesce(match_count, 10), 1), 100)`,
		`t."embedding" OPERATOR(%1$I.<=>) (SELECT v FROM q) AS d`,
		`sum(1.0 / (60 + r)) AS score`,
		`JOIN "api"."docs" t ON t.ctid = f.id ORDER BY f.score DESC`,
		`COMMENT ON FUNCTION "api"."hybrid_search_docs"(text, integer) IS '@gregale:rpc';`,
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("migration lacks %q:\n%s", want, sql)
		}
	}
}

func TestDataAPISearchTextRefusesWhatCannotWork(t *testing.T) {
	for name, args := range map[string][]string{
		"hybrid without text":       {"api.docs", "--embed-with", "text-embedding-3-small", "--source", "body", "--hybrid"},
		"hybrid without embeddings": {"api.docs", "--text", "body", "--hybrid"},
		"hybrid with own vectors":   {"api.docs", "--dimensions", "3", "--text", "body", "--hybrid"},
		"duplicate column":          {"api.docs", "--text", "body,body"},
		"text column is a source":   {"api.docs", "--text", "search_text"},
		"bad language":              {"api.docs", "--text", "body", "--language", "Eng lish"},
		"nothing to search":         {"api.docs"},
	} {
		if _, code := renderSearch(t, args...); code == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
}
