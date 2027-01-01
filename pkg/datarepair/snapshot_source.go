package datarepair

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
)

// snapshotSource is what a snapshot needs from the source catalog and pg_dump
// does not provide.
type snapshotSource struct {
	// roles is psql input that creates the roles the dump names. pg_dump leaves
	// roles out, and a policy or setting for a missing one stops the restore.
	roles string
	// excluded are exact pg_dump table patterns.
	excluded []string
}

// Only roles the dump itself names, and only their names: they get no login,
// password, membership or privilege. pg_ roles are built in.
const snapshotRolesSQL = `SELECT coalesce(string_agg(format(
 E'SELECT %L WHERE NOT EXISTS (SELECT FROM pg_catalog.pg_roles WHERE rolname=%L) \\gexec\n',
 format('CREATE ROLE %I NOLOGIN',r.rolname),r.rolname),'' ORDER BY r.rolname),'')
FROM pg_catalog.pg_roles r WHERE r.rolname !~ '^pg_' AND r.oid IN (
 SELECT unnest(polroles) FROM pg_catalog.pg_policy
 UNION SELECT s.setrole FROM pg_catalog.pg_db_role_setting s JOIN pg_catalog.pg_database d ON d.oid=s.setdatabase WHERE d.datname=current_database()
 UNION SELECT umuser FROM pg_catalog.pg_user_mappings)`

// A left-out table must not be able to change what the rehearsal proves. A
// check, trigger or view that uses one fails on the missing relation. Foreign
// keys would disappear with it, so refuse one that a repair could violate or
// cascade through.
const snapshotExcludedSQL = `WITH excluded AS (SELECT to_regclass(name)::oid AS id FROM unnest($1::text[]) name),
 listed AS (SELECT c.oid,n.nspname,c.relname FROM excluded x JOIN pg_catalog.pg_class c ON c.oid=x.id JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
  WHERE c.relkind='r' AND NOT c.relispartition AND n.nspname NOT IN ('gregale_repair','pg_catalog','information_schema')
  AND NOT EXISTS (SELECT FROM pg_catalog.pg_inherits i WHERE c.oid IN (i.inhrelid,i.inhparent))
  AND NOT EXISTS (SELECT FROM gregale_repair.enrollments e WHERE e.relation=c.oid))
SELECT nspname,relname FROM listed WHERE NOT EXISTS (SELECT FROM pg_catalog.pg_constraint f WHERE f.contype='f' AND (
 (f.confrelid IN (SELECT oid FROM listed) AND f.conrelid NOT IN (SELECT oid FROM listed)) OR
 (f.conrelid IN (SELECT oid FROM listed) AND f.confrelid NOT IN (SELECT oid FROM listed))))
ORDER BY nspname,relname`

func readSnapshotSource(ctx context.Context, cfg *pgx.ConnConfig, tables []string) (out snapshotSource, err error) {
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return out, &RehearsalError{Stage: "snapshot connection"}
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	if err = conn.QueryRow(ctx, snapshotRolesSQL).Scan(&out.roles); err != nil || len(out.roles) > api.DataRepairMaxPlanBytes {
		return out, &RehearsalError{Stage: "snapshot role inventory"}
	}
	if len(tables) == 0 {
		return out, nil
	}
	refused := &RehearsalError{Stage: "snapshot table selection: every excluded table must be an ordinary table that is not enrolled and has no foreign key to or from an included table"}
	rows, err := conn.Query(ctx, snapshotExcludedSQL, tables)
	if err != nil {
		return out, refused
	}
	out.excluded, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (string, error) {
		var schema, table string
		err := row.Scan(&schema, &table)
		return pgx.Identifier{schema, table}.Sanitize(), err
	})
	if err != nil || len(out.excluded) != len(tables) {
		return out, refused
	}
	return out, nil
}

// ParseExcludedTables reads the operator's comma-separated table list.
func ParseExcludedTables(raw string) ([]string, error) {
	if raw == "" {
		return nil, nil
	}
	tables := strings.Split(raw, ",")
	if len(tables) > api.DataRepairMaxExcludedTables {
		return nil, fmt.Errorf("%w: %d excluded tables, the limit is %d", ErrInvalid, len(tables), api.DataRepairMaxExcludedTables)
	}
	seen := make(map[string]bool, len(tables))
	for i, table := range tables {
		table = strings.TrimSpace(table)
		if table == "" || seen[table] {
			return nil, fmt.Errorf("%w: empty or repeated excluded table", ErrInvalid)
		}
		seen[table], tables[i] = true, table
	}
	return tables, nil
}
