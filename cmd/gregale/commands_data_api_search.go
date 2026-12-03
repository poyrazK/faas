package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/onebox-faas/faas/cmd/gregale/templates"
	"github.com/onebox-faas/faas/pkg/api"
)

// Vector search (ADR-20261129150000): `data-api search add SCHEMA.TABLE`
// writes a migration with a pgvector column, an HNSW index and a
// match_<table>(query_embedding, match_count) RPC that runs as the caller,
// so row-level security filters the matches. Embeddings come from the
// application (bring your own); the RPC takes them as double precision[]
// because the typed client and the release's RPC check know that type.
//
// With --embed-with MODEL (ADR-20261129170000) the Data API computes the
// embeddings: a trigger queues rows whose --source text changed, the
// runtime embeds them through the AI gateway, and the match function also
// takes a query text that the runtime embeds per call.

const (
	dataAPISearchMaxDimensions = 2000 // pgvector's HNSW limit for vector
	dataAPISearchMaxMatches    = 100
	dataAPISearchMaxSources    = 16
	dataAPISearchUsage         = "usage: gregale data-api search add SCHEMA.TABLE (--dimensions N | --embed-with MODEL --source COLUMNS [--dimensions N] | --text COLUMNS) [--text COLUMNS [--language CONFIG] [--hybrid]] [--embedding COLUMN] [--distance cosine|l2|inner] [--function NAME] [--migrations DIR] [--print]"
)

// dataAPISearchModel is what --embed-with accepts: a provider's model name,
// stored in the migration and sent to the AI gateway as is.
var dataAPISearchModel = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@-]{0,127}$`)

// dataAPISearchModelDimensions are the vector sizes of common embedding
// models, so --dimensions can be left out for them. Any other model needs
// --dimensions; text-embedding-3 models shorten to it.
var dataAPISearchModelDimensions = map[string]int{
	"text-embedding-3-small": 1536,
	"text-embedding-ada-002": 1536,
	"text-embedding-004":     768,
}

// dataAPISearchDistances maps a distance to its operator class and operator.
var dataAPISearchDistances = map[string][2]string{
	"cosine": {"vector_cosine_ops", "<=>"},
	"l2":     {"vector_l2_ops", "<->"},
	"inner":  {"vector_ip_ops", "<#>"},
}

type dataAPISearchSpec struct {
	schema, table string
	column        string
	dimensions    int
	distance      string
	function      string
	// model and sources are set with --embed-with: Gregale embeds sources.
	model   string
	sources []string
	// text, language and textColumn are set with --text (ADR-20261129190000):
	// full-text search; hybrid adds the fused keyword and vector function.
	text       []string
	language   string
	textColumn string
	hybrid     bool
}

func cmdDataAPISearch(args []string) int {
	if len(args) > 0 && args[0] == "status" {
		return cmdDataAPISearchStatus(args[1:])
	}
	if len(args) > 0 && args[0] == "drain" {
		return cmdDataAPISearchDrain(args[1:])
	}
	if len(args) > 0 && args[0] == "test" {
		return cmdDataAPISearchTest(args[1:])
	}
	if len(args) > 0 && args[0] == "costs" {
		return cmdDataAPISearchCost(args[1:])
	}
	if len(args) == 0 || args[0] != "add" {
		PrintUsage(os.Stderr, dataAPISearchUsage+"\n       "+dataAPISearchStatusUsage+"\n       "+dataAPISearchDrainUsage+
			"\n       "+dataAPISearchTestUsage+"\n       "+dataAPISearchCostUsage, "data-api")
		return 1
	}
	fs := newFlagSet("data-api search add", flag.ContinueOnError)
	column := fs.String("embedding", "embedding", "vector column; added when the table lacks it")
	dimensions := fs.Int("dimensions", 0, "embedding length, such as 1536; at most 2000")
	distance := fs.String("distance", "cosine", "cosine, l2 or inner (negative inner product)")
	function := fs.String("function", "", "RPC name (default match_<table>)")
	migrations := fs.String("migrations", dataAPIDefaultMigrationsDir, "migration directory whose sql/ receives the file")
	printOnly := fs.Bool("print", false, "print the migration instead of writing it")
	model := fs.String("embed-with", "", "embedding model the Data API calls through the AI gateway, such as text-embedding-3-small")
	sources := fs.String("source", "", "comma-separated text columns to embed (with --embed-with)")
	drainEvery := fs.String("drain-every", "", "also wake the parked Data API --app this often to embed queued rows (e.g. 10m)")
	appSlug := fs.String("app", "", "the Data API app, for --drain-every")
	text := fs.String("text", "", "comma-separated columns for full-text search, most important first, such as title,body")
	language := fs.String("language", "english", "text search configuration for --text, such as english, simple or german")
	textColumn := fs.String("text-column", "search_text", "generated tsvector column for --text")
	hybrid := fs.Bool("hybrid", false, "with --text and --embed-with, also write hybrid_search_<table> merging both rankings")
	if err := parseInterspersed(fs, args[1:]); err != nil {
		return 1
	}
	spec, err := parseDataAPISearchSpec(fs.Args(), *column, *dimensions, *distance, *function)
	if err == nil {
		err = spec.withEmbedder(*model, *sources, *dimensions, *text != "")
	}
	if err == nil {
		err = spec.withText(*text, *language, *textColumn, *hybrid)
	}
	schedule := ""
	if err == nil && (*drainEvery != "" || *appSlug != "") {
		schedule, err = dataAPISearchAddDrain(spec, *drainEvery, *appSlug, *printOnly)
	}
	if err != nil {
		PrintUsage(os.Stderr, dataAPISearchUsage, "data-api")
		return printErr("Invalid search", err)
	}
	sql, err := renderDataAPISearch(spec)
	if err != nil {
		return printErr("Could not render the migration", err)
	}
	if *printOnly {
		_, _ = fmt.Fprint(osStdout, sql)
		return 0
	}
	path, err := writeDataAPIMigration(*migrations, "search_"+spec.table, sql)
	if err != nil {
		return printErr("Could not write the migration", err)
	}
	PrintOK(osStdout, "Wrote %s", path)
	if schedule != "" {
		client, err := authedClient()
		if err != nil {
			return printErr("Not logged in; the migration is written but the drain schedule is not set", err)
		}
		receipt, err := setDataAPISearchDrain(context.Background(), client, *appSlug, schedule, *drainEvery)
		if err != nil {
			return printErr("The migration is written but the drain schedule is not set", err)
		}
		_, _ = fmt.Fprint(osStdout, dataAPISearchDrainText(receipt))
	}
	if spec.hybrid {
		_, _ = fmt.Fprintf(osStdout, "Search by keywords with %s.%s(query => 'text') and by keywords and meaning with %s.%s(query => 'text').\n", spec.schema, spec.textFunction(), spec.schema, spec.hybridFunction())
	} else if len(spec.text) > 0 {
		_, _ = fmt.Fprintf(osStdout, "Search by keywords with %s.%s(query => 'text'): quoted phrases, or, and -word work as in a web search.\n", spec.schema, spec.textFunction())
	}
	if spec.dimensions == 0 {
		_, _ = fmt.Fprintf(osStdout, "Ship the migration with `gregale data-api deploy NAME`. Adding the column rewrites the table once.\n")
		return 0
	}
	if spec.model != "" {
		_, _ = fmt.Fprintf(osStdout, "Enable pgvector once (%s) and bind an AI integration to the Data API app (`gregale add ai --app NAME`), then ship the migration with `gregale data-api deploy NAME`. Existing rows are embedded in the background; call %s.%s(query => 'text') to search.\n", dataAPIPgvectorHint, spec.schema, spec.function)
		return 0
	}
	_, _ = fmt.Fprintf(osStdout, "Enable pgvector once (%s), ship the migration with `gregale data-api deploy NAME`, then call %s.%s(query_embedding, match_count) with an embedding from your model.\n", dataAPIPgvectorHint, spec.schema, spec.function)
	return 0
}

// dataAPIPgvectorHint says how to enable pgvector. `postgres extensions
// enable` is a native PostgreSQL operation; a provider-backed database (and
// an account without native operations) enables it in SQL instead. The
// generated migration still never creates the extension itself
// (ADR-20261129150000).
const dataAPIPgvectorHint = "run gregale postgres extensions enable DATABASE vector on native PostgreSQL, or put CREATE EXTENSION IF NOT EXISTS vector in an earlier migration"

// dataAPISearchAddDrain checks search add's --drain-every and --app and
// returns the cron schedule.
func dataAPISearchAddDrain(spec dataAPISearchSpec, every, app string, printOnly bool) (string, error) {
	switch {
	case every == "" || app == "":
		return "", errors.New("--drain-every and --app go together")
	case spec.model == "":
		return "", errors.New("--drain-every needs --embed-with: without it the Data API embeds nothing")
	case printOnly:
		return "", errors.New("--drain-every changes the app; drop --print, or set it later with gregale data-api search drain")
	case every == "off":
		return "", errors.New("--drain-every off: use gregale data-api search drain NAME --every off")
	case !api.ValidAppSlug(app):
		return "", errors.New("--app must be an app name")
	}
	return dataAPISearchDrainSchedule(every)
}

func parseDataAPISearchSpec(args []string, column string, dimensions int, distance, function string) (dataAPISearchSpec, error) {
	if len(args) != 1 {
		return dataAPISearchSpec{}, errors.New("name exactly one SCHEMA.TABLE")
	}
	schema, table, ok := strings.Cut(args[0], ".")
	if !ok || !dataAPIPolicyIdent.MatchString(schema) || !dataAPIPolicyIdent.MatchString(table) {
		return dataAPISearchSpec{}, errors.New("use a lower-case SCHEMA.TABLE such as api.docs")
	}
	if schema == "public" {
		return dataAPISearchSpec{}, errors.New("the Data API serves the api schema; tables in public are not exposed")
	}
	if !dataAPIPolicyIdent.MatchString(column) {
		return dataAPISearchSpec{}, errors.New("--embedding must be a lower-case column name")
	}
	if dimensions < 0 || dimensions > dataAPISearchMaxDimensions {
		return dataAPISearchSpec{}, fmt.Errorf("--dimensions must be from 1 to %d, the embedding length of your model", dataAPISearchMaxDimensions)
	}
	if _, ok := dataAPISearchDistances[distance]; !ok {
		return dataAPISearchSpec{}, errors.New("--distance must be cosine, l2 or inner")
	}
	if function == "" {
		function = "match_" + table
	}
	if !dataAPIPolicyIdent.MatchString(function) || strings.HasPrefix(function, "_") {
		return dataAPISearchSpec{}, errors.New("--function must be a lower-case function name")
	}
	return dataAPISearchSpec{schema: schema, table: table, column: column, dimensions: dimensions, distance: distance, function: function}, nil
}

// withEmbedder applies --embed-with and --source. Without them the
// embeddings are the application's and --dimensions is required.
func (s *dataAPISearchSpec) withEmbedder(model, sources string, dimensions int, text bool) error {
	if model == "" {
		if sources != "" {
			return errors.New("--source needs --embed-with MODEL")
		}
		if dimensions == 0 && text {
			return nil
		}
		if dimensions == 0 {
			return fmt.Errorf("--dimensions must be from 1 to %d, the embedding length of your model", dataAPISearchMaxDimensions)
		}
		return nil
	}
	if !dataAPISearchModel.MatchString(model) {
		return errors.New("--embed-with must be a model name such as text-embedding-3-small")
	}
	if dimensions == 0 {
		dimensions = dataAPISearchModelDimensions[model]
	}
	if dimensions == 0 {
		return fmt.Errorf("--dimensions is required for %s: the length of its embeddings, at most %d", model, dataAPISearchMaxDimensions)
	}
	columns := strings.Split(sources, ",")
	if sources == "" || len(columns) > dataAPISearchMaxSources {
		return fmt.Errorf("--source names 1 to %d text columns to embed, such as title,body", dataAPISearchMaxSources)
	}
	seen := map[string]bool{}
	for _, c := range columns {
		if !dataAPIPolicyIdent.MatchString(c) || seen[c] || c == s.column {
			return errors.New("--source takes distinct lower-case column names other than the embedding column")
		}
		seen[c] = true
	}
	s.model, s.sources, s.dimensions = model, columns, dimensions
	return nil
}

// renderDataAPISearch writes an idempotent migration. It finds the schema
// pgvector is installed in when it runs, so the column, index and function
// name the extension's type and operator explicitly; the function's
// pg_catalog search path never resolves an operator someone else defined.
func renderDataAPISearch(s dataAPISearchSpec) (string, error) {
	var out string
	switch {
	case s.model != "":
		sql, err := renderDataAPIEmbeddedSearch(s)
		if err != nil {
			return "", err
		}
		out = sql
	case s.dimensions > 0:
		out = renderDataAPIVectorSearch(s)
	default:
		out = fmt.Sprintf("-- Generated by gregale data-api search add %s.%s --text %s --language %s.\nSET LOCAL lock_timeout = '5s';\n", s.schema, s.table, strings.Join(s.text, ","), s.language)
	}
	if len(s.text) > 0 {
		out += renderDataAPITextSearch(s)
	}
	if s.hybrid {
		out += renderDataAPIHybridSearch(s)
	}
	return out, nil
}

// renderDataAPIVectorSearch writes bring-your-own vector search.
func renderDataAPIVectorSearch(s dataAPISearchSpec) string {
	ops := dataAPISearchDistances[s.distance]
	rel := quoteDataAPIIdent(s.schema) + "." + quoteDataAPIIdent(s.table)
	fn := quoteDataAPIIdent(s.schema) + "." + quoteDataAPIIdent(s.function)
	signature := fn + "(double precision[], integer)"
	var b strings.Builder
	fmt.Fprintf(&b, "-- Generated by gregale data-api search add %s.%s --dimensions %d --embedding %s --distance %s.\n", s.schema, s.table, s.dimensions, s.column, s.distance)
	b.WriteString("-- Vector search (ADR-20261129150000): an HNSW index and an RPC that runs as\n")
	b.WriteString("-- the caller, so row-level security on the table filters every match.\n")
	b.WriteString("DO $gregale_search$\nDECLARE\n")
	b.WriteString("  ext text;\n")
	fmt.Fprintf(&b, "  rel regclass := %s::regclass;\n", quoteDataAPILiteral(rel))
	b.WriteString("BEGIN\n")
	b.WriteString("  SELECT n.nspname INTO ext FROM pg_extension e JOIN pg_namespace n ON n.oid = e.extnamespace WHERE e.extname = 'vector';\n")
	b.WriteString("  IF ext IS NULL THEN\n")
	b.WriteString("    RAISE EXCEPTION 'pgvector is not enabled on this database; " + dataAPIPgvectorHint + "';\n")
	b.WriteString("  END IF;\n")
	fmt.Fprintf(&b, "  EXECUTE format('ALTER TABLE %%s ADD COLUMN IF NOT EXISTS %%I %%I.vector(%d)', rel, %s, ext);\n", s.dimensions, quoteDataAPILiteral(s.column))
	fmt.Fprintf(&b, "  EXECUTE format('CREATE INDEX IF NOT EXISTS %%I ON %%s USING hnsw (%%I %%I.%s)', %s, rel, %s, ext);\n", ops[0], quoteDataAPILiteral(s.table+"_"+s.column+"_hnsw"), quoteDataAPILiteral(s.column))
	// Iterative scans keep reading the index while RLS filters out rows, so
	// a caller still gets up to match_count of their own matches.
	fmt.Fprintf(&b, "  EXECUTE format($sql$CREATE OR REPLACE FUNCTION %s(query_embedding double precision[], match_count integer DEFAULT 10)\n", fn)
	fmt.Fprintf(&b, "    RETURNS SETOF %s LANGUAGE sql STABLE SECURITY INVOKER\n", rel)
	b.WriteString("    SET search_path = pg_catalog SET hnsw.iterative_scan = strict_order AS $body$\n")
	fmt.Fprintf(&b, "      SELECT * FROM %s WHERE %s IS NOT NULL\n", rel, quoteDataAPIIdent(s.column))
	fmt.Fprintf(&b, "      ORDER BY %s OPERATOR(%%1$I.%s) query_embedding::%%1$I.vector(%d)\n", quoteDataAPIIdent(s.column), ops[1], s.dimensions)
	fmt.Fprintf(&b, "      LIMIT least(greatest(coalesce(match_count, 10), 1), %d)\n", dataAPISearchMaxMatches)
	b.WriteString("    $body$$sql$, ext);\n")
	b.WriteString("END\n$gregale_search$;\n")
	// The release grants EXECUTE to the Data API's login for annotated RPCs.
	fmt.Fprintf(&b, "REVOKE ALL ON FUNCTION %s FROM PUBLIC;\n", signature)
	fmt.Fprintf(&b, "COMMENT ON FUNCTION %s IS '@gregale:rpc';\n", signature)
	return b.String()
}

// renderDataAPIEmbeddedSearch writes the embedding queue (embeddings.sql)
// and the table's part: column, index, target row, the triggers that queue
// changed rows, a backfill of rows without a vector, and a match function
// taking query text or a vector. It replaces the bring-your-own signature.
func renderDataAPIEmbeddedSearch(s dataAPISearchSpec) (string, error) {
	shared, err := templates.FS.ReadFile("data-api/embeddings.sql")
	if err != nil {
		return "", err
	}
	ops := dataAPISearchDistances[s.distance]
	schema := quoteDataAPIIdent(s.schema)
	rel := schema + "." + quoteDataAPIIdent(s.table)
	fn := schema + "." + quoteDataAPIIdent(s.function)
	signature := fn + "(text, double precision[], integer)"
	col := quoteDataAPIIdent(s.column)
	quoted := make([]string, len(s.sources))
	changed := make([]string, len(s.sources))
	for i, c := range s.sources {
		quoted[i] = quoteDataAPIIdent(c)
		changed[i] = fmt.Sprintf("OLD.%s IS DISTINCT FROM NEW.%s", quoted[i], quoted[i])
	}
	var b strings.Builder
	fmt.Fprintf(&b, "-- Generated by gregale data-api search add %s.%s --embed-with %s --source %s --dimensions %d --embedding %s --distance %s.\n",
		s.schema, s.table, s.model, strings.Join(s.sources, ","), s.dimensions, s.column, s.distance)
	b.WriteString("SET LOCAL lock_timeout = '5s';\n\n")
	b.WriteString(strings.ReplaceAll(string(shared), "{{schema}}", s.schema))
	fmt.Fprintf(&b, "\n-- %s: the Data API embeds %s with %s.\n", rel, strings.Join(s.sources, ", "), s.model)
	b.WriteString("DO $gregale_search$\nDECLARE\n  ext text;\n  keys text;\n")
	fmt.Fprintf(&b, "  rel regclass := %s::regclass;\n", quoteDataAPILiteral(rel))
	b.WriteString("BEGIN\n")
	b.WriteString("  SELECT n.nspname INTO ext FROM pg_extension e JOIN pg_namespace n ON n.oid = e.extnamespace WHERE e.extname = 'vector';\n")
	b.WriteString("  IF ext IS NULL THEN\n")
	b.WriteString("    RAISE EXCEPTION 'pgvector is not enabled on this database; " + dataAPIPgvectorHint + "';\n")
	b.WriteString("  END IF;\n")
	b.WriteString("  SELECT string_agg(format('%L, t.%I', a.attname, a.attname), ', ') INTO keys\n")
	b.WriteString("    FROM pg_index i CROSS JOIN LATERAL unnest(i.indkey) k(attnum) JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.attnum\n")
	b.WriteString("   WHERE i.indrelid = rel AND i.indisprimary;\n")
	b.WriteString("  IF keys IS NULL THEN\n")
	fmt.Fprintf(&b, "    RAISE EXCEPTION '%s.%s needs a primary key for embeddings';\n", s.schema, s.table)
	b.WriteString("  END IF;\n")
	fmt.Fprintf(&b, "  EXECUTE format('ALTER TABLE %%s ADD COLUMN IF NOT EXISTS %%I %%I.vector(%d)', rel, %s, ext);\n", s.dimensions, quoteDataAPILiteral(s.column))
	fmt.Fprintf(&b, "  EXECUTE format('CREATE INDEX IF NOT EXISTS %%I ON %%s USING hnsw (%%I %%I.%s)', %s, rel, %s, ext);\n", ops[0], quoteDataAPILiteral(s.table+"_"+s.column+"_hnsw"), quoteDataAPILiteral(s.column))
	hybrid := "NULL"
	if s.hybrid {
		hybrid = quoteDataAPILiteral(s.hybridFunction())
	}
	fmt.Fprintf(&b, "  INSERT INTO %s.gregale_embed_targets (relation_name, embedding_column, source_columns, model, dimensions, match_function, hybrid_function)\n", schema)
	fmt.Fprintf(&b, "  VALUES (%s, %s, %s, %s, %d, %s, %s)\n", quoteDataAPILiteral(s.table), quoteDataAPILiteral(s.column),
		quoteDataAPILiteral("{"+strings.Join(s.sources, ",")+"}"), quoteDataAPILiteral(s.model), s.dimensions, quoteDataAPILiteral(s.function), hybrid)
	b.WriteString("  ON CONFLICT (relation_name) DO UPDATE SET embedding_column = EXCLUDED.embedding_column, source_columns = EXCLUDED.source_columns,\n")
	// A later search add without --hybrid keeps an existing hybrid function's query embedding.
	fmt.Fprintf(&b, "    model = EXCLUDED.model, dimensions = EXCLUDED.dimensions, match_function = EXCLUDED.match_function,\n    hybrid_function = coalesce(EXCLUDED.hybrid_function, %s.gregale_embed_targets.hybrid_function);\n", schema)
	// A row inserted with its own vector is not embedded again.
	b.WriteString("  EXECUTE format('DROP TRIGGER IF EXISTS gregale_embed_insert ON %s', rel);\n")
	fmt.Fprintf(&b, "  EXECUTE format('CREATE TRIGGER gregale_embed_insert AFTER INSERT ON %%s FOR EACH ROW WHEN (NEW.%s IS NULL) EXECUTE FUNCTION gregale_embed.enqueue()', rel);\n", col)
	b.WriteString("  EXECUTE format('DROP TRIGGER IF EXISTS gregale_embed_update ON %s', rel);\n")
	fmt.Fprintf(&b, "  EXECUTE format('CREATE TRIGGER gregale_embed_update AFTER UPDATE OF %s ON %%s FOR EACH ROW WHEN (%s) EXECUTE FUNCTION gregale_embed.enqueue()', rel);\n",
		strings.Join(quoted, ", "), strings.Join(changed, " OR "))
	// Existing rows without a vector are embedded in the background.
	fmt.Fprintf(&b, "  EXECUTE format('INSERT INTO %s.gregale_embed_jobs (relation_name, row_key) SELECT %%L, jsonb_build_object(%%s) FROM %%s t WHERE t.%%I IS NULL ON CONFLICT (relation_name, row_key) DO NOTHING', %s, keys, rel, %s);\n",
		schema, quoteDataAPILiteral(s.table), quoteDataAPILiteral(s.column))
	fmt.Fprintf(&b, "  DROP FUNCTION IF EXISTS %s(double precision[], integer);\n", fn)
	fmt.Fprintf(&b, "  EXECUTE format($sql$CREATE OR REPLACE FUNCTION %s(query text DEFAULT NULL, query_embedding double precision[] DEFAULT NULL, match_count integer DEFAULT 10)\n", fn)
	fmt.Fprintf(&b, "    RETURNS SETOF %s LANGUAGE sql STABLE SECURITY INVOKER\n", rel)
	b.WriteString("    SET search_path = pg_catalog SET hnsw.iterative_scan = strict_order AS $body$\n")
	fmt.Fprintf(&b, "      SELECT * FROM %s WHERE %s IS NOT NULL\n", rel, col)
	fmt.Fprintf(&b, "      ORDER BY %s OPERATOR(%%1$I.%s) coalesce(query_embedding, %s.gregale_embed_query(%s, query))::%%1$I.vector(%d)\n",
		col, ops[1], schema, quoteDataAPILiteral(s.model), s.dimensions)
	fmt.Fprintf(&b, "      LIMIT least(greatest(coalesce(match_count, 10), 1), %d)\n", dataAPISearchMaxMatches)
	b.WriteString("    $body$$sql$, ext);\n")
	b.WriteString("END\n$gregale_search$;\n")
	fmt.Fprintf(&b, "REVOKE ALL ON FUNCTION %s FROM PUBLIC;\n", signature)
	fmt.Fprintf(&b, "COMMENT ON FUNCTION %s IS '@gregale:rpc';\n", signature)
	return b.String(), nil
}

// writeDataAPIMigration writes sql as the next numbered file in dir/sql. It
// never replaces a file another tool wrote meanwhile (O_EXCL).
func writeDataAPIMigration(migrations, suffix, sql string) (string, error) {
	dir := filepath.Join(migrations, "sql")
	name, err := nextDataAPIMigrationName(dir, suffix)
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, name)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return "", err
	}
	if _, err = f.WriteString(sql); err == nil {
		err = f.Close()
	} else {
		_ = f.Close()
	}
	if err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}
