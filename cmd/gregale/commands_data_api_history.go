// adr: 20261130180000 — data-api history records who changed which columns
// of a table's rows, readable by whoever can read the row.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale/templates"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	dataAPIHistoryUsage        = "usage: gregale data-api history <add|show|restore> ..."
	dataAPIHistoryAddUsage     = "usage: gregale data-api history add SCHEMA.TABLE [--exclude COLUMNS] [--keep DURATION] [--migrations DIR] [--print]"
	dataAPIHistoryShowUsage    = "usage: gregale data-api history show NAME SCHEMA.TABLE COL=VALUE [COL=VALUE...] [--limit N]"
	dataAPIHistoryRestoreUsage = "usage: gregale data-api history restore NAME (ENTRY | --request ID | --job JOB) [--as-of] [--force] [--schema SCHEMA] [--yes]"
	dataAPIHistoryMaxLimit     = 200
	dataAPIHistoryMaxKeep      = 3650 * 24 * time.Hour
)

// dataAPIHistorySpec is what history add records for one table.
type dataAPIHistorySpec struct {
	schema, table string
	exclude       []string
	keepDays      int // 0 keeps entries forever
}

func (s dataAPIHistorySpec) function() string { return "history_" + s.table }

func cmdDataAPIHistory(args []string) int {
	if len(args) > 0 && args[0] == "add" {
		return cmdDataAPIHistoryAdd(args[1:])
	}
	if len(args) > 0 && args[0] == "show" {
		return cmdDataAPIHistoryShow(args[1:])
	}
	if len(args) > 0 && args[0] == "restore" {
		return cmdDataAPIHistoryRestore(args[1:])
	}
	PrintUsage(os.Stderr, dataAPIHistoryUsage+"\n       "+dataAPIHistoryAddUsage+"\n       "+dataAPIHistoryShowUsage+"\n       "+dataAPIHistoryRestoreUsage, "data-api")
	return 1
}

func cmdDataAPIHistoryAdd(args []string) int {
	fs := newFlagSet("data-api history add", flag.ContinueOnError)
	exclude := fs.String("exclude", "", "comma-separated columns never recorded, such as password_hash")
	keep := fs.String("keep", "", "delete entries older than this, such as 90d (default: keep forever)")
	migrations := fs.String("migrations", dataAPIDefaultMigrationsDir, "migration directory whose sql/ receives the file")
	printOnly := fs.Bool("print", false, "print the migration instead of writing it")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 1 {
		PrintUsage(os.Stderr, dataAPIHistoryAddUsage, "data-api")
		return 1
	}
	spec, err := parseDataAPIHistorySpec(fs.Arg(0), *exclude, *keep)
	if err != nil {
		return printErr("Invalid history", err)
	}
	sql, err := renderDataAPIHistory(spec)
	if err != nil {
		return printErr("Could not render the migration", err)
	}
	if *printOnly {
		_, _ = fmt.Fprint(osStdout, sql)
		return 0
	}
	path, err := writeDataAPIMigration(*migrations, "history_"+spec.table, sql)
	if err != nil {
		return printErr("Could not write the migration", err)
	}
	PrintOK(osStdout, "Wrote %s", path)
	_, _ = fmt.Fprintf(osStdout, "Ship it with `gregale data-api deploy NAME`. Every change to %s.%s is then recorded; read a row's history with %s.%s(row_key => '{\"id\": 1}') or `gregale data-api history show NAME %s.%s id=1`.\n",
		spec.schema, spec.table, spec.schema, spec.function(), spec.schema, spec.table)
	return 0
}

// parseDataAPIHistorySpec validates history add's table, --exclude and --keep.
func parseDataAPIHistorySpec(relation, exclude, keep string) (dataAPIHistorySpec, error) {
	schema, table, ok := strings.Cut(relation, ".")
	if !ok || !dataAPIIdentifier(schema) || !dataAPIIdentifier(table) || strings.HasPrefix(table, "gregale_") {
		return dataAPIHistorySpec{}, fmt.Errorf("%q must be SCHEMA.TABLE in lowercase", relation)
	}
	if len("history_"+table) > 63 {
		return dataAPIHistorySpec{}, fmt.Errorf("%s is too long for its history function history_%s (63 characters at most)", table, table)
	}
	spec := dataAPIHistorySpec{schema: schema, table: table}
	for _, column := range splitColumns(exclude) {
		if !dataAPIIdentifier(column) {
			return spec, fmt.Errorf("--exclude column %q must be a lowercase identifier", column)
		}
		if !slices.Contains(spec.exclude, column) {
			spec.exclude = append(spec.exclude, column)
		}
	}
	if keep != "" {
		d, err := parseDataAPIDays(keep)
		if err != nil {
			return spec, err
		}
		spec.keepDays = d
	}
	return spec, nil
}

// parseDataAPIDays reads a whole number of days: 90d, or a Go duration in
// whole days such as 720h.
func parseDataAPIDays(value string) (int, error) {
	invalid := fmt.Errorf("--keep %q must be whole days from 1d to 3650d, such as 90d", value)
	if days, ok := strings.CutSuffix(value, "d"); ok {
		n, err := strconv.Atoi(days)
		if err != nil || n < 1 || n > int(dataAPIHistoryMaxKeep/(24*time.Hour)) {
			return 0, invalid
		}
		return n, nil
	}
	d, err := time.ParseDuration(value)
	if err != nil || d < 24*time.Hour || d > dataAPIHistoryMaxKeep || d%(24*time.Hour) != 0 {
		return 0, invalid
	}
	return int(d / (24 * time.Hour)), nil
}

// renderDataAPIHistory writes the shared history objects (history.sql) and
// the table's part: its tracked row, the trigger and history_<table>.
func renderDataAPIHistory(s dataAPIHistorySpec) (string, error) {
	shared, err := templates.FS.ReadFile("data-api/history.sql")
	if err != nil {
		return "", err
	}
	schema := quoteDataAPIIdent(s.schema)
	rel := schema + "." + quoteDataAPIIdent(s.table)
	fn := schema + "." + quoteDataAPIIdent(s.function())
	signature := fn + "(jsonb, integer, bigint)"
	keep := "NULL"
	if s.keepDays > 0 {
		keep = quoteDataAPILiteral(strconv.Itoa(s.keepDays)+" days") + "::interval"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "-- Generated by gregale data-api history add %s.%s", s.schema, s.table)
	if len(s.exclude) > 0 {
		fmt.Fprintf(&b, " --exclude %s", strings.Join(s.exclude, ","))
	}
	if s.keepDays > 0 {
		fmt.Fprintf(&b, " --keep %dd", s.keepDays)
	}
	b.WriteString(".\nSET LOCAL lock_timeout = '5s';\n\n")
	b.WriteString(strings.ReplaceAll(string(shared), "{{schema}}", s.schema))
	fmt.Fprintf(&b, "\n-- %s: record every change, with who made it.\n", rel)
	b.WriteString("DO $gregale_history$\nDECLARE\n  keys text[];\n  skipped text[];\n")
	fmt.Fprintf(&b, "  rel regclass := %s::regclass;\n", quoteDataAPILiteral(rel))
	b.WriteString("BEGIN\n")
	b.WriteString("  SELECT array_agg(a.attname::text ORDER BY k.ord) INTO keys\n")
	b.WriteString("    FROM pg_index i CROSS JOIN LATERAL unnest(i.indkey) WITH ORDINALITY k(attnum, ord) JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.attnum\n")
	b.WriteString("   WHERE i.indrelid = rel AND i.indisprimary;\n")
	b.WriteString("  IF keys IS NULL THEN\n")
	fmt.Fprintf(&b, "    RAISE EXCEPTION '%s.%s needs a primary key for row history';\n", s.schema, s.table)
	b.WriteString("  END IF;\n")
	// Vectors and tsvectors are derived and large: never recorded.
	b.WriteString("  SELECT coalesce(array_agg(a.attname::text ORDER BY a.attnum), '{}') INTO skipped FROM pg_attribute a JOIN pg_type t ON t.oid = a.atttypid\n")
	b.WriteString("   WHERE a.attrelid = rel AND a.attnum > 0 AND NOT a.attisdropped AND t.typname IN ('tsvector', 'vector', 'halfvec', 'sparsevec');\n")
	fmt.Fprintf(&b, "  skipped := skipped || %s::text[];\n", quoteDataAPILiteral("{"+strings.Join(s.exclude, ",")+"}"))
	b.WriteString("  INSERT INTO gregale_history.tracked (relation_schema, relation_name, key_columns, excluded_columns, keep)\n")
	fmt.Fprintf(&b, "  VALUES (%s, %s, keys, skipped, %s)\n", quoteDataAPILiteral(s.schema), quoteDataAPILiteral(s.table), keep)
	b.WriteString("  ON CONFLICT (relation_schema, relation_name) DO UPDATE SET key_columns = EXCLUDED.key_columns, excluded_columns = EXCLUDED.excluded_columns, keep = EXCLUDED.keep;\n")
	b.WriteString("  EXECUTE format('DROP TRIGGER IF EXISTS gregale_history ON %s', rel);\n")
	b.WriteString("  EXECUTE format('CREATE TRIGGER gregale_history AFTER INSERT OR UPDATE OR DELETE ON %s FOR EACH ROW EXECUTE FUNCTION gregale_history.record()', rel);\n")
	b.WriteString("END\n$gregale_history$;\n\n")
	// SECURITY INVOKER: the entries' RLS shows only rows the caller can read.
	fmt.Fprintf(&b, "CREATE OR REPLACE FUNCTION %s(row_key jsonb, max_entries integer DEFAULT 50, before_id bigint DEFAULT NULL)\n", fn)
	fmt.Fprintf(&b, "  RETURNS SETOF %s.history_entry LANGUAGE sql STABLE SECURITY INVOKER SET search_path = pg_catalog AS $body$\n", schema)
	b.WriteString("    SELECT e.id, e.op, e.changed, e.old_values, e.new_values, e.truncated, e.actor_sub, e.actor_access, e.actor_job, e.request_id, e.changed_at, e.restored_from\n")
	b.WriteString("      FROM gregale_history.entries e\n")
	// Positional parameters: in a SQL function a column named like a
	// parameter (row_key) would win, matching every entry.
	fmt.Fprintf(&b, "     WHERE e.relation_schema = %s AND e.relation_name = %s AND e.row_key = $1 AND ($3 IS NULL OR e.id < $3)\n",
		quoteDataAPILiteral(s.schema), quoteDataAPILiteral(s.table))
	fmt.Fprintf(&b, "     ORDER BY e.id DESC LIMIT least(greatest(coalesce($2, 50), 1), %d)\n", dataAPIHistoryMaxLimit)
	b.WriteString("  $body$;\n")
	// The release grants EXECUTE to the Data API's login for annotated RPCs.
	fmt.Fprintf(&b, "REVOKE ALL ON FUNCTION %s FROM PUBLIC;\n", signature)
	fmt.Fprintf(&b, "COMMENT ON FUNCTION %s IS '@gregale:rpc';\n", signature)
	return b.String(), nil
}

func cmdDataAPIHistoryShow(args []string) int {
	fs := newFlagSet("data-api history show", flag.ContinueOnError)
	limit := fs.Int("limit", 20, "entries to show, newest first (1 to 200)")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() < 3 || !api.ValidAppSlug(fs.Arg(0)) || *limit < 1 || *limit > dataAPIHistoryMaxLimit {
		PrintUsage(os.Stderr, dataAPIHistoryShowUsage, "data-api")
		return 1
	}
	schema, table, ok := strings.Cut(fs.Arg(1), ".")
	key, err := dataAPIHookWhen(fs.Args()[2:])
	if err == nil && (!ok || !dataAPIIdentifier(schema) || !dataAPIIdentifier(table)) {
		err = fmt.Errorf("%q must be SCHEMA.TABLE", fs.Arg(1))
	}
	if err != nil {
		return printErr("Invalid row", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	receipt, err := dataAPIHistoryShow(context.Background(), client, fs.Arg(0), schema, table, key, *limit)
	if err != nil {
		return printErr("Could not read the row's history", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(receipt))
	}
	_, _ = fmt.Fprint(osStdout, dataAPIHistoryText(receipt))
	return 0
}

// dataAPIHistoryEntry is one history_entry row.
type dataAPIHistoryEntry struct {
	ID          int64                      `json:"id"`
	Op          string                     `json:"op"`
	Changed     []string                   `json:"changed"`
	OldValues   map[string]json.RawMessage `json:"old_values"`
	NewValues   map[string]json.RawMessage `json:"new_values"`
	Truncated   bool                       `json:"truncated"`
	ActorSub    string                     `json:"actor_sub"`
	ActorAccess string                     `json:"actor_access"`
	ActorJob    string                     `json:"actor_job"`
	RequestID   string                     `json:"request_id"`
	ChangedAt   time.Time                  `json:"changed_at"`
	// RestoredFrom names the entry a restore put back (amendment 1).
	RestoredFrom *int64 `json:"restored_from,omitempty"`
}

type dataAPIHistoryReceipt struct {
	App     string                     `json:"app"`
	Table   string                     `json:"table"`
	Key     map[string]json.RawMessage `json:"row_key"`
	Subject string                     `json:"subject,omitempty"`
	Entries []dataAPIHistoryEntry      `json:"entries"`
}

// dataAPIHistoryShow calls history_<table> through the MCP data tools read
// route, as their subject: the caller sees the history of rows it can read.
func dataAPIHistoryShow(ctx context.Context, client *api.Client, slug, schema, table string, key map[string]json.RawMessage, limit int) (dataAPIHistoryReceipt, error) {
	receipt := dataAPIHistoryReceipt{App: slug, Table: schema + "." + table, Key: key, Entries: []dataAPIHistoryEntry{}}
	settings, err := client.DataAPIMCPSettings(ctx, slug)
	if err != nil {
		return receipt, err
	}
	if !settings.Enabled {
		return receipt, fmt.Errorf("history show reads through the API's MCP data tools; turn them on with `gregale data-api configure %s --mcp on --mcp-read-only`", slug)
	}
	receipt.Subject = settings.Subject
	rowKey, _ := json.Marshal(key)
	query := url.Values{"row_key": {string(rowKey)}, "max_entries": {strconv.Itoa(limit)}}.Encode()
	answer, err := client.DataAPIMCP(ctx, slug, api.DataAPIMCPRequest{Operation: api.DataAPIMCPReadRPC, Schema: schema, Function: "history_" + table, Query: query})
	if err != nil {
		return receipt, err
	}
	switch {
	case answer.Status == 404 || dataAPIProblemCode(answer.Body) == "PGRST202":
		return receipt, fmt.Errorf("%s.%s has no history; add it with `gregale data-api history add %s.%s` and deploy", schema, table, schema, table)
	case answer.Status != 200:
		return receipt, errors.New(dataAPISearchError(answer))
	}
	if err := json.Unmarshal(answer.Body, &receipt.Entries); err != nil {
		return receipt, fmt.Errorf("the history answer is not readable: %w", err)
	}
	return receipt, nil
}

func dataAPIHistoryText(r dataAPIHistoryReceipt) string {
	var b strings.Builder
	fmt.Fprintf(&b, "History of %s %s", r.Table, dataAPIHookWhenText(r.Key))
	if r.Subject != "" {
		fmt.Fprintf(&b, " as %s", r.Subject)
	}
	b.WriteString(", newest first:\n")
	if len(r.Entries) == 0 {
		b.WriteString("  no entries the caller can see (the row may not exist, or its policies hide it)\n")
		return b.String()
	}
	for _, e := range r.Entries {
		fmt.Fprintf(&b, "\n#%d  %s  %s by %s", e.ID, e.ChangedAt.UTC().Format("2006-01-02 15:04:05Z"), e.Op, dataAPIHistoryActor(e))
		if e.RestoredFrom != nil {
			fmt.Fprintf(&b, ", restoring #%d", *e.RestoredFrom)
		}
		b.WriteString("\n")
		if e.Truncated {
			fmt.Fprintf(&b, "  changed %s (values over 64 KiB not kept)\n", strings.Join(e.Changed, ", "))
			continue
		}
		for _, line := range dataAPIHistoryDiff(e) {
			b.WriteString("  " + line + "\n")
		}
	}
	return b.String()
}

func dataAPIHistoryActor(e dataAPIHistoryEntry) string {
	who := e.ActorAccess
	switch {
	case e.ActorAccess == "cron" && e.ActorJob != "":
		who = "job " + e.ActorJob
	case e.ActorAccess == "sql":
		who = "SQL as " + e.ActorSub
	case e.ActorSub != "":
		who += " " + e.ActorSub
	}
	if e.ActorAccess == "cron" && e.ActorSub != "" {
		who += " as " + e.ActorSub
	}
	if e.RequestID != "" {
		who += " (request " + e.RequestID + ")"
	}
	return who
}

// dataAPIHistoryTarget is what history restore puts back: one entry (or
// the row as of it), every change of a request, or a job's latest run.
type dataAPIHistoryTarget struct {
	Entry   int64
	Request string
	Job     string
	AsOf    bool
	Force   bool
	DryRun  bool
}

// dataAPIHistoryStep is one row a restore changes (or would change).
type dataAPIHistoryStep struct {
	EntryID   int64                      `json:"entry_id"`
	Table     string                     `json:"table"`
	RowKey    map[string]json.RawMessage `json:"row_key"`
	Action    string                     `json:"action"`
	Before    map[string]json.RawMessage `json:"before"`
	After     map[string]json.RawMessage `json:"after"`
	Conflicts []string                   `json:"conflicts"`
}

type dataAPIHistoryRestoreReceipt struct {
	App       string               `json:"app"`
	Subject   string               `json:"subject,omitempty"`
	Applied   bool                 `json:"applied"`
	DryRun    bool                 `json:"dry_run"`
	Refused   bool                 `json:"refused"`
	RequestID string               `json:"request_id,omitempty"`
	Steps     []dataAPIHistoryStep `json:"steps"`
}

func cmdDataAPIHistoryRestore(args []string) int {
	fs := newFlagSet("data-api history restore", flag.ContinueOnError)
	request := fs.String("request", "", "undo every change this request id made")
	job := fs.String("job", "", "undo every change of this scheduled job's latest run")
	asOf := fs.Bool("as-of", false, "put the whole row back as it was right after ENTRY")
	force := fs.Bool("force", false, "restore even when a later change touched the same columns")
	schema := fs.String("schema", "api", "schema holding history_restore (any schema with a history table)")
	yes := fs.Bool("yes", false, "apply the restore; without it, only show what it would change")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() < 1 || fs.NArg() > 2 || !api.ValidAppSlug(fs.Arg(0)) {
		PrintUsage(os.Stderr, dataAPIHistoryRestoreUsage, "data-api")
		return 1
	}
	target, err := parseDataAPIHistoryTarget(fs.Arg(1), *request, *job, *asOf)
	if err == nil && !dataAPIIdentifier(*schema) {
		err = fmt.Errorf("--schema %q must be a lowercase identifier", *schema)
	}
	if err != nil {
		return printErr("Invalid restore", err)
	}
	target.Force, target.DryRun = *force, !*yes
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	receipt, err := dataAPIHistoryRestore(context.Background(), client, fs.Arg(0), *schema, target)
	if err != nil {
		return printErr("Could not restore", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(receipt))
	}
	_, _ = fmt.Fprint(osStdout, dataAPIHistoryRestoreText(receipt))
	if receipt.Refused {
		return 1
	}
	return 0
}

// parseDataAPIHistoryTarget takes exactly one of ENTRY, --request and --job.
func parseDataAPIHistoryTarget(entry, request, job string, asOf bool) (dataAPIHistoryTarget, error) {
	target := dataAPIHistoryTarget{Request: request, Job: job, AsOf: asOf}
	named := 0
	for _, s := range []string{entry, request, job} {
		if s != "" {
			named++
		}
	}
	if named != 1 {
		return target, errors.New("name one entry (its #number in history show), --request ID or --job JOB")
	}
	if entry != "" {
		id, err := strconv.ParseInt(strings.TrimPrefix(entry, "#"), 10, 64)
		if err != nil || id < 1 {
			return target, fmt.Errorf("entry %q must be a history entry number such as 42", entry)
		}
		target.Entry = id
	}
	switch {
	case asOf && entry == "":
		return target, errors.New("--as-of restores a row as of one entry; name the entry")
	case len(request) > 64:
		return target, errors.New("--request must be at most 64 characters")
	case job != "" && !dataAPIJobName.MatchString(job):
		return target, fmt.Errorf("--job %q is not a job name", job)
	}
	return target, nil
}

// dataAPIHistoryRestore calls history_restore or history_undo_request
// through the MCP data tools write route, as their subject: RLS decides
// which rows the restore may write. A dry run rolls back inside the call.
func dataAPIHistoryRestore(ctx context.Context, client *api.Client, slug, schema string, target dataAPIHistoryTarget) (dataAPIHistoryRestoreReceipt, error) {
	receipt := dataAPIHistoryRestoreReceipt{App: slug, Steps: []dataAPIHistoryStep{}}
	settings, err := client.DataAPIMCPSettings(ctx, slug)
	if err != nil {
		return receipt, err
	}
	if !settings.Enabled || settings.ReadOnly {
		return receipt, fmt.Errorf("history restore writes through the API's MCP data tools; turn them on with writes: `gregale data-api configure %s --mcp on`", slug)
	}
	receipt.Subject = settings.Subject
	function, args := "history_restore", map[string]any{"entry_id": target.Entry, "as_of": target.AsOf, "force": target.Force, "dry_run": target.DryRun}
	if target.Entry == 0 {
		function, args = "history_undo_request", map[string]any{"force": target.Force, "dry_run": target.DryRun}
		if target.Request != "" {
			args["request_id"] = target.Request
		} else {
			args["job"] = target.Job
		}
	}
	body, _ := json.Marshal(args)
	answer, err := client.DataAPIMCP(ctx, slug, api.DataAPIMCPRequest{Operation: api.DataAPIMCPWriteRPC, Schema: schema, Function: function, Body: body})
	if err != nil {
		return receipt, err
	}
	switch {
	case answer.Status == 404 && dataAPIProblemCode(answer.Body) == "PGRST202":
		return receipt, fmt.Errorf("%s has no %s; add history to a table in it with `gregale data-api history add %s.TABLE` and deploy (or pass --schema)", schema, function, schema)
	case answer.Status != 200:
		return receipt, errors.New(dataAPISearchError(answer))
	}
	if err := json.Unmarshal(answer.Body, &receipt); err != nil {
		return receipt, fmt.Errorf("the restore answer is not readable: %w", err)
	}
	receipt.App, receipt.Subject = slug, settings.Subject
	return receipt, nil
}

func dataAPIHistoryRestoreText(r dataAPIHistoryRestoreReceipt) string {
	var b strings.Builder
	switch {
	case r.Refused:
		b.WriteString("Restore refused: a later change touched the same columns. Nothing changed.\n")
	case r.Applied:
		b.WriteString("Restored")
	default:
		b.WriteString("Dry run: nothing changed. The restore would")
	}
	if r.Subject != "" && !r.Refused {
		fmt.Fprintf(&b, " (as %s)", r.Subject)
	}
	if !r.Refused {
		b.WriteString(":\n")
	}
	for _, step := range r.Steps {
		fmt.Fprintf(&b, "\n#%d %s %s: %s\n", step.EntryID, step.Table, dataAPIHookWhenText(step.RowKey), dataAPIHistoryStepAction(step.Action))
		for _, line := range dataAPIHistoryStepDiff(step) {
			b.WriteString("  " + line + "\n")
		}
		if len(step.Conflicts) > 0 {
			fmt.Fprintf(&b, "  conflict: changed since: %s\n", strings.Join(step.Conflicts, ", "))
		}
	}
	switch {
	case r.Refused:
		b.WriteString("\nCheck the row with `gregale data-api history show`; --force restores anyway.\n")
	case !r.Applied:
		b.WriteString("\nApply it with --yes.\n")
	}
	return b.String()
}

func dataAPIHistoryStepAction(action string) string {
	switch action {
	case "insert":
		return "insert the row again"
	case "delete":
		return "delete the row"
	case "update":
		return "update"
	}
	return "already as it was; nothing to do"
}

// dataAPIHistoryStepDiff prints col: now -> restored, sorted by column.
func dataAPIHistoryStepDiff(step dataAPIHistoryStep) []string {
	columns := make([]string, 0, len(step.After)+len(step.Before))
	for column := range step.After {
		columns = append(columns, column)
	}
	for column := range step.Before {
		if _, ok := step.After[column]; !ok {
			columns = append(columns, column)
		}
	}
	slices.Sort(columns)
	lines := make([]string, 0, len(columns))
	for _, column := range columns {
		switch step.Action {
		case "insert":
			lines = append(lines, fmt.Sprintf("+ %s: %s", column, dataAPIHistoryValue(step.After[column])))
		case "delete":
			lines = append(lines, fmt.Sprintf("- %s: %s", column, dataAPIHistoryValue(step.Before[column])))
		case "update":
			lines = append(lines, fmt.Sprintf("%s: %s -> %s", column, dataAPIHistoryValue(step.Before[column]), dataAPIHistoryValue(step.After[column])))
		}
	}
	return lines
}

// dataAPIHistoryDiff prints col: old -> new for updates, and the row's
// columns for inserts (+) and deletes (-), sorted by column.
func dataAPIHistoryDiff(e dataAPIHistoryEntry) []string {
	values := e.NewValues
	if e.Op == "delete" {
		values = e.OldValues
	}
	columns := make([]string, 0, len(values))
	for column := range values {
		columns = append(columns, column)
	}
	if e.Op == "update" {
		columns = slices.Clone(e.Changed)
	}
	slices.Sort(columns)
	lines := make([]string, 0, len(columns))
	for _, column := range columns {
		switch e.Op {
		case "update":
			lines = append(lines, fmt.Sprintf("%s: %s -> %s", column, dataAPIHistoryValue(e.OldValues[column]), dataAPIHistoryValue(e.NewValues[column])))
		case "insert":
			lines = append(lines, fmt.Sprintf("+ %s: %s", column, dataAPIHistoryValue(values[column])))
		default:
			lines = append(lines, fmt.Sprintf("- %s: %s", column, dataAPIHistoryValue(values[column])))
		}
	}
	return lines
}

func dataAPIHistoryValue(raw json.RawMessage) string {
	text := string(raw)
	if text == "" {
		text = "null"
	}
	if runes := []rune(text); len(runes) > dataAPISearchPreviewChars {
		text = string(runes[:dataAPISearchPreviewChars-1]) + "…"
	}
	return text
}
