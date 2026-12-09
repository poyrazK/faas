// Package datamove copies a Supabase project's database, or any PostgreSQL
// database, into a Gregale Data API from the user's machine
// (ADR-20261208120000 §3): schema through pg_dump, data through COPY under one
// exported snapshot, Supabase policies translated to Gregale's claims, then a
// verify pass and a top-up of what changed since the copy.
package datamove

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Kind names the source.
type Kind string

const (
	Supabase Kind = "supabase"
	Postgres Kind = "postgres"
)

// ParseKind accepts supabase or postgres.
func ParseKind(s string) (Kind, error) {
	switch Kind(s) {
	case Supabase, Postgres:
		return Kind(s), nil
	}
	return "", fmt.Errorf("unknown source %q: use supabase or postgres", s)
}

// supabaseManaged are schemas Supabase owns. They are never copied as
// schema; their data comes over through Auth import and Storage instead.
var supabaseManaged = map[string]bool{
	"auth": true, "storage": true, "realtime": true, "_realtime": true, "_analytics": true,
	"graphql": true, "graphql_public": true, "extensions": true, "vault": true,
	"pgsodium": true, "pgsodium_masks": true, "net": true, "cron": true, "pgbouncer": true,
	"supabase_functions": true, "supabase_migrations": true, "pgtle": true, "tiger": true,
	"tiger_data": true, "topology": true,
}

// internalExtensions come with the platform on Supabase (or with every
// PostgreSQL) and are not recreated on Gregale.
var internalExtensions = map[string]bool{
	"plpgsql": true, "pg_graphql": true, "supabase_vault": true, "pgsodium": true,
	"pg_net": true, "pgjwt": true, "pg_stat_statements": true, "pg_cron": true,
	"pgtle": true, "pg_tle": true, "wrappers": true, "supautils": true,
}

// Copied reports whether schema is moved as schema from a kind of source.
func Copied(kind Kind, schema string) bool {
	if schema == "information_schema" || strings.HasPrefix(schema, "pg_") {
		return false
	}
	return kind != Supabase || !supabaseManaged[schema]
}

// TargetSchema is where a source schema lands: Supabase and PostgREST serve
// public, the Data API serves api.
func TargetSchema(schema string) string {
	if schema == "public" {
		return "api"
	}
	return schema
}

// Table is one source table the move copies.
type Table struct {
	Schema   string   `json:"schema"`
	Name     string   `json:"name"`
	Columns  []string `json:"columns"`
	Key      []string `json:"key,omitempty"`
	Identity []string `json:"identity,omitempty"`
	RLS      bool     `json:"rls"`
	Changes  int64    `json:"changes"`
	Parents  []string `json:"parents,omitempty"`
}

// Source is the table's schema.name; Target is where it lands.
func (t Table) Source() string { return ident(t.Schema) + "." + ident(t.Name) }
func (t Table) Target() string { return ident(TargetSchema(t.Schema)) + "." + ident(t.Name) }
func (t Table) String() string { return t.Schema + "." + t.Name }

// Policy is one source row-level security policy.
type Policy struct {
	Schema, Table, Name, Command string
	Permissive                   bool
	Roles                        []string
	Using, Check                 *string
}

func (p Policy) String() string { return p.Schema + "." + p.Table + " policy " + p.Name }

// Problem is something the move cannot carry over exactly. It is reported,
// never guessed; the owner resolves it before switching traffic.
type Problem struct {
	Object string `json:"object"`
	Reason string `json:"reason"`
}

// Inventory is what a source holds and how the move treats it.
type Inventory struct {
	Kind       Kind
	Schemas    []string
	Tables     []Table
	Sequences  []string
	Policies   []Policy
	Extensions []string
	Functions  []string
	// Skip are source catalog OIDs pg_dump must leave out, with the reason
	// each is reported.
	Skip     map[uint32]Problem
	Problems []Problem
}

// SetSessionSQL makes text forms of values identical on both ends, so
// checksums compare and dumps read the same.
const SetSessionSQL = `SET TIME ZONE 'UTC'; SET datestyle = 'ISO, MDY'; SET intervalstyle = 'postgres'; SET extra_float_digits = 1; SET bytea_output = 'hex'; SELECT pg_catalog.set_config('search_path', '', false)`

// Inspect reads the source catalog. q runs inside the export transaction,
// so it sees exactly what is copied.
func Inspect(ctx context.Context, q pgx.Tx, kind Kind) (*Inventory, error) {
	inv := &Inventory{Kind: kind, Skip: map[uint32]Problem{}}
	rows, err := q.Query(ctx, `SELECT nspname FROM pg_namespace ORDER BY nspname`)
	if err != nil {
		return nil, fmt.Errorf("list schemas: %w", err)
	}
	schemas, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("list schemas: %w", err)
	}
	for _, s := range schemas {
		if Copied(kind, s) {
			inv.Schemas = append(inv.Schemas, s)
		}
	}
	if len(inv.Schemas) == 0 {
		return nil, fmt.Errorf("the source has no schema to copy")
	}
	steps := []func(context.Context, pgx.Tx) error{inv.tables, inv.keys, inv.foreignKeys, inv.sequences, inv.policies, inv.extensions, inv.functions, inv.dependents, inv.triggers, inv.skippedParts}
	for _, step := range steps {
		if err := step(ctx, q); err != nil {
			return nil, err
		}
	}
	sort.Slice(inv.Problems, func(i, j int) bool { return inv.Problems[i].Object < inv.Problems[j].Object })
	return inv, nil
}

func (inv *Inventory) problem(object, reason string) {
	inv.Problems = append(inv.Problems, Problem{Object: object, Reason: reason})
}

func (inv *Inventory) skip(oid uint32, object, reason string) {
	inv.Skip[oid] = Problem{Object: object, Reason: reason}
	inv.problem(object, reason)
}

// tables lists ordinary and partitioned tables (not partitions, whose rows
// arrive through their parent) with the columns COPY writes.
func (inv *Inventory) tables(ctx context.Context, q pgx.Tx) error {
	rows, err := q.Query(ctx, `
SELECT n.nspname, c.relname, c.relrowsecurity,
       coalesce(array_agg(a.attname::text ORDER BY a.attnum) FILTER (WHERE a.attnum > 0 AND NOT a.attisdropped AND a.attgenerated = ''), '{}'),
       coalesce(array_agg(a.attname::text ORDER BY a.attnum) FILTER (WHERE a.attnum > 0 AND NOT a.attisdropped AND a.attidentity = 'a'), '{}')
FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace
LEFT JOIN pg_attribute a ON a.attrelid = c.oid
WHERE c.relkind IN ('r', 'p') AND NOT c.relispartition AND n.nspname = ANY($1)
  AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid = 'pg_class'::regclass AND d.objid = c.oid AND d.deptype = 'e')
GROUP BY n.nspname, c.relname, c.relrowsecurity
ORDER BY 1, 2`, inv.Schemas)
	if err != nil {
		return fmt.Errorf("list tables: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var t Table
		if err := rows.Scan(&t.Schema, &t.Name, &t.RLS, &t.Columns, &t.Identity); err != nil {
			return fmt.Errorf("list tables: %w", err)
		}
		inv.Tables = append(inv.Tables, t)
	}
	return rows.Err()
}

func (inv *Inventory) table(schema, name string) *Table {
	for i := range inv.Tables {
		if inv.Tables[i].Schema == schema && inv.Tables[i].Name == name {
			return &inv.Tables[i]
		}
	}
	return nil
}

// keys records each table's primary key, else its first unique key whose
// columns are all NOT NULL; the top-up merges on it.
func (inv *Inventory) keys(ctx context.Context, q pgx.Tx) error {
	rows, err := q.Query(ctx, `
SELECT n.nspname, c.relname, array_agg(a.attname::text ORDER BY k.ord)
FROM pg_index i
JOIN pg_class c ON c.oid = i.indrelid
JOIN pg_namespace n ON n.oid = c.relnamespace
CROSS JOIN LATERAL unnest(i.indkey) WITH ORDINALITY AS k(attnum, ord)
JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum = k.attnum
WHERE n.nspname = ANY($1) AND i.indisunique AND i.indimmediate AND i.indisvalid AND i.indpred IS NULL AND i.indexprs IS NULL AND k.ord <= i.indnkeyatts
GROUP BY n.nspname, c.relname, i.indexrelid, i.indisprimary
HAVING bool_and(a.attnotnull)
ORDER BY n.nspname, c.relname, i.indisprimary DESC, i.indexrelid`, inv.Schemas)
	if err != nil {
		return fmt.Errorf("list keys: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var schema, name string
		var cols []string
		if err := rows.Scan(&schema, &name, &cols); err != nil {
			return fmt.Errorf("list keys: %w", err)
		}
		if t := inv.table(schema, name); t != nil && t.Key == nil {
			t.Key = cols
		}
	}
	return rows.Err()
}

// foreignKeys records parent tables (for load order) and skips constraints
// that point into a schema the move does not copy, such as auth.users.
func (inv *Inventory) foreignKeys(ctx context.Context, q pgx.Tx) error {
	rows, err := q.Query(ctx, `
SELECT con.oid, con.conname, cn.nspname, c.relname, pn.nspname, p.relname
FROM pg_constraint con
JOIN pg_class c ON c.oid = con.conrelid JOIN pg_namespace cn ON cn.oid = c.relnamespace
JOIN pg_class p ON p.oid = con.confrelid JOIN pg_namespace pn ON pn.oid = p.relnamespace
WHERE con.contype = 'f' AND cn.nspname = ANY($1)
ORDER BY 3, 4, 2`, inv.Schemas)
	if err != nil {
		return fmt.Errorf("list foreign keys: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var oid uint32
		var name, schema, table, parentSchema, parent string
		if err := rows.Scan(&oid, &name, &schema, &table, &parentSchema, &parent); err != nil {
			return fmt.Errorf("list foreign keys: %w", err)
		}
		object := schema + "." + table + " foreign key " + name
		if !Copied(inv.Kind, parentSchema) {
			inv.skip(oid, object, fmt.Sprintf("references %s.%s, which the move does not copy; Gregale Auth users live in the Auth app, so keep the column and drop the constraint", parentSchema, parent))
			continue
		}
		if t := inv.table(schema, table); t != nil && (parentSchema != schema || parent != table) {
			t.Parents = append(t.Parents, parentSchema+"."+parent)
		}
	}
	return rows.Err()
}

// sequences lists sequences whose position the move carries over.
func (inv *Inventory) sequences(ctx context.Context, q pgx.Tx) error {
	rows, err := q.Query(ctx, `
SELECT quote_ident(n.nspname) || '.' || quote_ident(c.relname)
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind = 'S' AND n.nspname = ANY($1)
  AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid = 'pg_class'::regclass AND d.objid = c.oid AND d.deptype = 'e')
ORDER BY 1`, inv.Schemas)
	if err != nil {
		return fmt.Errorf("list sequences: %w", err)
	}
	inv.Sequences, err = pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("list sequences: %w", err)
	}
	return nil
}

// policies reads policies with fully qualified expressions; the session's
// empty search_path makes pg_get_expr qualify every name.
func (inv *Inventory) policies(ctx context.Context, q pgx.Tx) error {
	rows, err := q.Query(ctx, `
SELECT pol.oid, n.nspname, c.relname, pol.polname,
       CASE pol.polcmd WHEN 'r' THEN 'SELECT' WHEN 'a' THEN 'INSERT' WHEN 'w' THEN 'UPDATE' WHEN 'd' THEN 'DELETE' ELSE 'ALL' END,
       pol.polpermissive,
       ARRAY(SELECT CASE WHEN r = 0 THEN 'public' ELSE pg_get_userbyid(r)::text END FROM unnest(pol.polroles) r),
       pg_get_expr(pol.polqual, pol.polrelid), pg_get_expr(pol.polwithcheck, pol.polrelid)
FROM pg_policy pol
JOIN pg_class c ON c.oid = pol.polrelid JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = ANY($1)
ORDER BY 2, 3, 4`, inv.Schemas)
	if err != nil {
		return fmt.Errorf("list policies: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var oid uint32
		var p Policy
		if err := rows.Scan(&oid, &p.Schema, &p.Table, &p.Name, &p.Command, &p.Permissive, &p.Roles, &p.Using, &p.Check); err != nil {
			return fmt.Errorf("list policies: %w", err)
		}
		inv.Policies = append(inv.Policies, p)
	}
	return rows.Err()
}

// extensions lists extensions the target must have before the schema loads.
func (inv *Inventory) extensions(ctx context.Context, q pgx.Tx) error {
	rows, err := q.Query(ctx, `SELECT e.extname, n.nspname FROM pg_extension e JOIN pg_namespace n ON n.oid = e.extnamespace ORDER BY 1`)
	if err != nil {
		return fmt.Errorf("list extensions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var name, schema string
		if err := rows.Scan(&name, &schema); err != nil {
			return fmt.Errorf("list extensions: %w", err)
		}
		if !internalExtensions[name] {
			inv.Extensions = append(inv.Extensions, name+"@"+schema)
		}
	}
	return rows.Err()
}

// functions lists user functions and reports the ones whose source names a
// schema that moves or is not copied: their bodies are text, so neither the
// public → api move nor the auth shim reaches them.
func (inv *Inventory) functions(ctx context.Context, q pgx.Tx) error {
	rows, err := q.Query(ctx, `
SELECT n.nspname, p.proname, pg_get_function_identity_arguments(p.oid), p.prosrc, coalesce(p.proconfig, '{}')
FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
WHERE n.nspname = ANY($1) AND p.prokind IN ('f', 'p')
  AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid = 'pg_proc'::regclass AND d.objid = p.oid AND d.deptype = 'e')
ORDER BY 1, 2, 3`, inv.Schemas)
	if err != nil {
		return fmt.Errorf("list functions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var schema, name, args, src string
		var config []string
		if err := rows.Scan(&schema, &name, &args, &src, &config); err != nil {
			return fmt.Errorf("list functions: %w", err)
		}
		object := schema + "." + name + "(" + args + ")"
		inv.Functions = append(inv.Functions, object)
		body := strings.ToLower(src)
		for _, ref := range []string{"auth.users", "auth.identities", "auth.sessions", "storage.objects", "storage.buckets"} {
			if strings.Contains(body, ref) {
				inv.problem(object, "its body reads "+ref+", which the move does not copy")
				break
			}
		}
		if strings.Contains(body, "public.") {
			inv.problem(object, "its body names public.*; the tables are now in api, so change those names to api.*")
		}
	}
	return rows.Err()
}

// dependents skips views and other relations that read a schema the move
// does not copy: they would fail to load.
func (inv *Inventory) dependents(ctx context.Context, q pgx.Tx) error {
	// Recursive: a view over a skipped view is skipped too, or it would fail
	// to load.
	rows, err := q.Query(ctx, `
WITH RECURSIVE reads AS (
  SELECT DISTINCT w.ev_class AS oid, r.oid AS ref
  FROM pg_rewrite w
  JOIN pg_depend d ON d.classid = 'pg_rewrite'::regclass AND d.objid = w.oid AND d.refclassid = 'pg_class'::regclass
  JOIN pg_class r ON r.oid = d.refobjid
  WHERE r.oid <> w.ev_class
), skipped AS (
  SELECT r.oid, r.ref FROM reads r
  JOIN pg_class c ON c.oid = r.oid JOIN pg_namespace n ON n.oid = c.relnamespace
  JOIN pg_class x ON x.oid = r.ref JOIN pg_namespace xn ON xn.oid = x.relnamespace
  WHERE n.nspname = ANY($1) AND NOT (xn.nspname = ANY($1)) AND xn.nspname NOT IN ('pg_catalog', 'information_schema')
  UNION
  SELECT r.oid, r.ref FROM reads r JOIN skipped s ON s.oid = r.ref
)
SELECT DISTINCT ON (s.oid) s.oid, n.nspname, c.relname, xn.nspname, x.relname
FROM skipped s
JOIN pg_class c ON c.oid = s.oid JOIN pg_namespace n ON n.oid = c.relnamespace
JOIN pg_class x ON x.oid = s.ref JOIN pg_namespace xn ON xn.oid = x.relnamespace
WHERE n.nspname = ANY($1)
ORDER BY s.oid`, inv.Schemas)
	if err != nil {
		return fmt.Errorf("list views: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var oid uint32
		var schema, name, refSchema, ref string
		if err := rows.Scan(&oid, &schema, &name, &refSchema, &ref); err != nil {
			return fmt.Errorf("list views: %w", err)
		}
		if _, done := inv.Skip[oid]; !done {
			inv.skip(oid, schema+"."+name, fmt.Sprintf("reads %s.%s, which the move does not copy", refSchema, ref))
		}
	}
	return rows.Err()
}

// triggers skips triggers that run a function in a schema the move does not
// copy, such as Supabase's Database Webhooks (supabase_functions.http_request):
// they would fail to load and roll the whole move back. Functions of an
// extension the move installs stay.
func (inv *Inventory) triggers(ctx context.Context, q pgx.Tx) error {
	rows, err := q.Query(ctx, `
SELECT t.oid, n.nspname, c.relname, t.tgname, fn.nspname, p.proname
FROM pg_trigger t
JOIN pg_class c ON c.oid = t.tgrelid JOIN pg_namespace n ON n.oid = c.relnamespace
JOIN pg_proc p ON p.oid = t.tgfoid JOIN pg_namespace fn ON fn.oid = p.pronamespace
WHERE NOT t.tgisinternal AND n.nspname = ANY($1)
  AND NOT (fn.nspname = ANY($1)) AND fn.nspname NOT IN ('pg_catalog', 'information_schema')
  AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid = 'pg_proc'::regclass AND d.objid = p.oid AND d.deptype = 'e')
ORDER BY t.oid`, inv.Schemas)
	if err != nil {
		return fmt.Errorf("list triggers: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var oid uint32
		var schema, table, name, fnSchema, fn string
		if err := rows.Scan(&oid, &schema, &table, &name, &fnSchema, &fn); err != nil {
			return fmt.Errorf("list triggers: %w", err)
		}
		inv.skip(oid, fmt.Sprintf("%s.%s trigger %s", schema, table, name), fmt.Sprintf("runs %s.%s, which the move does not copy (for a Supabase Database Webhook, use a Data API change hook)", fnSchema, fn))
	}
	return rows.Err()
}

// skippedParts skips the indexes and triggers of relations skipped above (a
// materialized view's index would name a relation that never loads). They
// go with their relation, which is already listed, so they add no problem.
func (inv *Inventory) skippedParts(ctx context.Context, q pgx.Tx) error {
	if len(inv.Skip) == 0 {
		return nil
	}
	relations := make([]uint32, 0, len(inv.Skip))
	for oid := range inv.Skip {
		relations = append(relations, oid)
	}
	rows, err := q.Query(ctx, `
SELECT indexrelid, indrelid FROM pg_index WHERE indrelid = ANY($1::oid[])
UNION ALL
SELECT oid, tgrelid FROM pg_trigger WHERE tgrelid = ANY($1::oid[]) AND NOT tgisinternal`, relations)
	if err != nil {
		return fmt.Errorf("list parts of skipped relations: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var oid, relation uint32
		if err := rows.Scan(&oid, &relation); err != nil {
			return fmt.Errorf("list parts of skipped relations: %w", err)
		}
		if _, done := inv.Skip[oid]; !done {
			inv.Skip[oid] = inv.Skip[relation]
		}
	}
	return rows.Err()
}

// LoadOrder returns tables with every parent before its children; tables in
// a foreign-key cycle keep their catalog order after the rest.
func (inv *Inventory) LoadOrder() []Table {
	done := map[string]bool{}
	var out []Table
	for progress := true; progress; {
		progress = false
		for _, t := range inv.Tables {
			if done[t.String()] {
				continue
			}
			ready := true
			for _, p := range t.Parents {
				if !done[p] && inv.has(p) {
					ready = false
				}
			}
			if ready {
				done[t.String()], progress = true, true
				out = append(out, t)
			}
		}
	}
	for _, t := range inv.Tables {
		if !done[t.String()] {
			out = append(out, t)
		}
	}
	return out
}

func (inv *Inventory) has(name string) bool {
	for _, t := range inv.Tables {
		if t.String() == name {
			return true
		}
	}
	return false
}

// Counters reads each table's lifetime insert, update and delete count. A
// move reads them before it exports its snapshot, so a write that races the
// snapshot shows up as a change later rather than being missed.
func Counters(ctx context.Context, conn *pgx.Conn) (map[string]int64, error) {
	// Writes to a partition count on the partition: add them to the root
	// table the move copies.
	rows, err := conn.Query(ctx, `
SELECT rn.nspname || '.' || r.relname, sum(s.n_tup_ins + s.n_tup_upd + s.n_tup_del)::bigint
FROM pg_stat_user_tables s
JOIN pg_class r ON r.oid = coalesce(pg_partition_root(s.relid), s.relid)
JOIN pg_namespace rn ON rn.oid = r.relnamespace
GROUP BY 1`)
	if err != nil {
		return nil, fmt.Errorf("read table counters: %w", err)
	}
	out := map[string]int64{}
	var name string
	var n int64
	_, err = pgx.ForEachRow(rows, []any{&name, &n}, func() error {
		out[name] = n
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read table counters: %w", err)
	}
	return out, nil
}

func ident(name string) string { return `"` + strings.ReplaceAll(name, `"`, `""`) + `"` }

func literal(value string) string { return "'" + strings.ReplaceAll(value, "'", "''") + "'" }

func idents(names []string) string {
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = ident(n)
	}
	return strings.Join(quoted, ", ")
}
