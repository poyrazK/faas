package main

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Full-text and hybrid search (ADR-20261129190000): `search add --text
// COLUMNS` adds a generated tsvector column over the columns (weighted A, B,
// C, then D in the order given), a GIN index and search_<table>(query,
// match_count), which reads web-search syntax (quoted phrases, or, -word)
// and ranks with ts_rank_cd. With --hybrid on a table the Data API embeds,
// hybrid_search_<table>(query, match_count) merges the keyword and vector
// rankings with reciprocal rank fusion. Both run as the caller, so
// row-level security filters every match.

const (
	dataAPISearchMaxTextColumns = 16
	// dataAPISearchRRFK is reciprocal rank fusion's constant: a row ranked
	// r-th in a list scores 1/(k + r).
	dataAPISearchRRFK = 60
	// dataAPISearchHybridPool is how many candidates each ranking offers
	// per requested match.
	dataAPISearchHybridPool = 3
)

// dataAPISearchLanguage is a text search configuration name such as english
// or simple; the migration casts it to regconfig, so an unknown one fails
// there and names itself.
var dataAPISearchLanguage = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

var dataAPISearchWeights = []string{"A", "B", "C"}

// withText applies --text, --language, --text-column and --hybrid.
func (s *dataAPISearchSpec) withText(text, language, column string, hybrid bool) error {
	if text == "" {
		if hybrid {
			return errors.New("--hybrid needs --text COLUMNS and --embed-with MODEL")
		}
		return nil
	}
	columns := strings.Split(text, ",")
	if len(columns) > dataAPISearchMaxTextColumns {
		return fmt.Errorf("--text names 1 to %d columns, such as title,body", dataAPISearchMaxTextColumns)
	}
	if !dataAPIPolicyIdent.MatchString(column) || column == s.column {
		return errors.New("--text-column must be a lower-case column name other than the embedding column")
	}
	seen := map[string]bool{}
	for _, c := range columns {
		if !dataAPIPolicyIdent.MatchString(c) || seen[c] || c == column || c == s.column {
			return errors.New("--text takes distinct lower-case column names other than the search columns")
		}
		seen[c] = true
	}
	if !dataAPISearchLanguage.MatchString(language) {
		return errors.New("--language must be a text search configuration such as english, simple or german")
	}
	if hybrid && s.model == "" {
		return errors.New("--hybrid needs --embed-with MODEL: the Data API embeds each query for the vector half")
	}
	names := []string{"search_" + s.table}
	if hybrid {
		names = append(names, "hybrid_search_"+s.table)
	}
	for _, name := range names {
		if !dataAPIPolicyIdent.MatchString(name) || name == s.function {
			return fmt.Errorf("%s is not a usable function name; shorten the table name", name)
		}
	}
	s.text, s.language, s.textColumn, s.hybrid = columns, language, column, hybrid
	return nil
}

func (s dataAPISearchSpec) textFunction() string   { return "search_" + s.table }
func (s dataAPISearchSpec) hybridFunction() string { return "hybrid_search_" + s.table }

// renderDataAPITextSearch writes the keyword half: the generated column (a
// generated column of the same name is replaced, so a changed --text takes
// effect; any other column of that name stops the migration), the index and
// search_<table>.
func renderDataAPITextSearch(s dataAPISearchSpec) string {
	schema := quoteDataAPIIdent(s.schema)
	rel := schema + "." + quoteDataAPIIdent(s.table)
	fn := schema + "." + quoteDataAPIIdent(s.textFunction())
	col := quoteDataAPIIdent(s.textColumn)
	lang := quoteDataAPILiteral(s.language) + "::regconfig"
	parts := make([]string, len(s.text))
	for i, c := range s.text {
		weight := "D"
		if i < len(dataAPISearchWeights) {
			weight = dataAPISearchWeights[i]
		}
		parts[i] = fmt.Sprintf("setweight(to_tsvector(%s, coalesce(%s::text, '')), '%s')", lang, quoteDataAPIIdent(c), weight)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\n-- %s: full-text search over %s (%s), ranked by ts_rank_cd.\n", rel, strings.Join(s.text, ", "), s.language)
	b.WriteString("DO $gregale_text$\nDECLARE\n")
	fmt.Fprintf(&b, "  rel regclass := %s::regclass;\n", quoteDataAPILiteral(rel))
	b.WriteString("  generated \"char\";\nBEGIN\n")
	fmt.Fprintf(&b, "  SELECT a.attgenerated INTO generated FROM pg_attribute a WHERE a.attrelid = rel AND a.attname = %s AND NOT a.attisdropped;\n", quoteDataAPILiteral(s.textColumn))
	b.WriteString("  IF generated = '' THEN\n")
	fmt.Fprintf(&b, "    RAISE EXCEPTION '%s.%s already has a column %s that search did not add; pass --text-column NAME';\n", s.schema, s.table, s.textColumn)
	b.WriteString("  ELSIF generated IS NOT NULL THEN\n")
	fmt.Fprintf(&b, "    EXECUTE format('ALTER TABLE %%s DROP COLUMN %%I', rel, %s);\n", quoteDataAPILiteral(s.textColumn))
	b.WriteString("  END IF;\nEND\n$gregale_text$;\n")
	fmt.Fprintf(&b, "ALTER TABLE %s ADD COLUMN %s tsvector GENERATED ALWAYS AS (\n  %s) STORED;\n", rel, col, strings.Join(parts, "\n  || "))
	fmt.Fprintf(&b, "CREATE INDEX IF NOT EXISTS %s ON %s USING gin (%s);\n", quoteDataAPIIdent(s.table+"_"+s.textColumn+"_gin"), rel, col)
	fmt.Fprintf(&b, "CREATE OR REPLACE FUNCTION %s(query text, match_count integer DEFAULT 10)\n", fn)
	fmt.Fprintf(&b, "  RETURNS SETOF %s LANGUAGE sql STABLE SECURITY INVOKER SET search_path = pg_catalog AS $body$\n", rel)
	fmt.Fprintf(&b, "    SELECT t.* FROM %s t\n", rel)
	fmt.Fprintf(&b, "    WHERE t.%s @@ websearch_to_tsquery(%s, query)\n", col, lang)
	fmt.Fprintf(&b, "    ORDER BY ts_rank_cd(t.%s, websearch_to_tsquery(%s, query)) DESC\n", col, lang)
	fmt.Fprintf(&b, "    LIMIT least(greatest(coalesce(match_count, 10), 1), %d)\n", dataAPISearchMaxMatches)
	b.WriteString("$body$;\n")
	signature := fn + "(text, integer)"
	fmt.Fprintf(&b, "REVOKE ALL ON FUNCTION %s FROM PUBLIC;\n", signature)
	fmt.Fprintf(&b, "COMMENT ON FUNCTION %s IS '@gregale:rpc';\n", signature)
	return b.String()
}

// renderDataAPIHybridSearch writes hybrid_search_<table>: each ranking offers
// its best candidates (index scans, ordered by an InitPlan value), and rows
// are ordered by the sum of 1/(k + rank) over the rankings they appear in.
// The query vector is the one the Data API computed for this text
// (gregale_embed_query checks the header against model and text).
func renderDataAPIHybridSearch(s dataAPISearchSpec) string {
	ops := dataAPISearchDistances[s.distance]
	schema := quoteDataAPIIdent(s.schema)
	rel := schema + "." + quoteDataAPIIdent(s.table)
	fn := schema + "." + quoteDataAPIIdent(s.hybridFunction())
	tsv, emb := quoteDataAPIIdent(s.textColumn), quoteDataAPIIdent(s.column)
	lang := quoteDataAPILiteral(s.language) + "::regconfig"
	limit := fmt.Sprintf("least(greatest(coalesce(match_count, 10), 1), %d)", dataAPISearchMaxMatches)
	var b strings.Builder
	fmt.Fprintf(&b, "\n-- %s: hybrid search, keyword and vector rankings merged by reciprocal rank fusion.\n", rel)
	b.WriteString("DO $gregale_hybrid$\nDECLARE\n  ext text;\nBEGIN\n")
	b.WriteString("  SELECT n.nspname INTO ext FROM pg_extension e JOIN pg_namespace n ON n.oid = e.extnamespace WHERE e.extname = 'vector';\n")
	fmt.Fprintf(&b, "  EXECUTE format($sql$CREATE OR REPLACE FUNCTION %s(query text, match_count integer DEFAULT 10)\n", fn)
	fmt.Fprintf(&b, "    RETURNS SETOF %s LANGUAGE sql STABLE SECURITY INVOKER\n", rel)
	b.WriteString("    SET search_path = pg_catalog SET hnsw.iterative_scan = strict_order AS $body$\n")
	fmt.Fprintf(&b, "      WITH q AS MATERIALIZED (SELECT websearch_to_tsquery(%s, query) AS tsq,\n", lang)
	fmt.Fprintf(&b, "          %s.gregale_embed_query(%s, query)::%%1$I.vector(%d) AS v),\n", schema, quoteDataAPILiteral(s.model), s.dimensions)
	b.WriteString("        keyword AS (SELECT id, row_number() OVER (ORDER BY rank DESC) AS r FROM (\n")
	fmt.Fprintf(&b, "          SELECT t.ctid AS id, ts_rank_cd(t.%s, (SELECT tsq FROM q)) AS rank FROM %s t\n", tsv, rel)
	fmt.Fprintf(&b, "          WHERE t.%s @@ (SELECT tsq FROM q) ORDER BY rank DESC LIMIT %d * %s) k),\n", tsv, dataAPISearchHybridPool, limit)
	b.WriteString("        semantic AS (SELECT id, row_number() OVER (ORDER BY d) AS r FROM (\n")
	fmt.Fprintf(&b, "          SELECT t.ctid AS id, t.%s OPERATOR(%%1$I.%s) (SELECT v FROM q) AS d FROM %s t\n", emb, ops[1], rel)
	fmt.Fprintf(&b, "          WHERE t.%s IS NOT NULL ORDER BY d LIMIT %d * %s) v),\n", emb, dataAPISearchHybridPool, limit)
	fmt.Fprintf(&b, "        fused AS (SELECT id, sum(1.0 / (%d + r)) AS score FROM (SELECT id, r FROM keyword UNION ALL SELECT id, r FROM semantic) u GROUP BY id)\n", dataAPISearchRRFK)
	fmt.Fprintf(&b, "      SELECT t.* FROM fused f JOIN %s t ON t.ctid = f.id ORDER BY f.score DESC LIMIT %s\n", rel, limit)
	b.WriteString("    $body$$sql$, ext);\n")
	b.WriteString("END\n$gregale_hybrid$;\n")
	signature := fn + "(text, integer)"
	fmt.Fprintf(&b, "REVOKE ALL ON FUNCTION %s FROM PUBLIC;\n", signature)
	fmt.Fprintf(&b, "COMMENT ON FUNCTION %s IS '@gregale:rpc';\n", signature)
	return b.String()
}
