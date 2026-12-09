package api

import (
	"context"
	"net/http"
	"net/url"
)

// ManagedPostgresSchemaSQL reads the public schema in a single statement.
// The provider runs it with search_path pinned to pg_catalog.
const ManagedPostgresSchemaSQL = `WITH public_schema AS (
  SELECT oid FROM pg_catalog.pg_namespace WHERE nspname = 'public'
), relations AS (
  SELECT c.oid, c.relname, c.relkind
  FROM pg_catalog.pg_class c JOIN public_schema s ON s.oid = c.relnamespace
  WHERE c.relkind IN ('r', 'p', 'v', 'm', 'f')
)
SELECT 'schema' AS kind, '' AS relation, 'public' AS name, '' AS definition FROM public_schema
UNION ALL
SELECT 'relation', relname::text, '', relkind::text FROM relations
UNION ALL
SELECT 'column', r.relname::text, a.attname::text,
       pg_catalog.format('%s%s (position %s)', pg_catalog.format_type(a.atttypid, a.atttypmod),
         CASE WHEN a.attnotnull THEN ' NOT NULL' ELSE '' END,
         row_number() OVER (PARTITION BY r.oid ORDER BY a.attnum))
FROM relations r JOIN pg_catalog.pg_attribute a ON a.attrelid = r.oid
WHERE a.attnum > 0 AND NOT a.attisdropped
UNION ALL
SELECT 'primary_key', r.relname::text, k.conname::text, pg_catalog.pg_get_constraintdef(k.oid)
FROM relations r JOIN pg_catalog.pg_constraint k ON k.conrelid = r.oid WHERE k.contype = 'p'
UNION ALL
SELECT 'index', r.relname::text, c.relname::text,
       pg_catalog.pg_get_indexdef(i.indexrelid) || CASE WHEN i.indisvalid THEN '' ELSE ' (invalid)' END
FROM relations r JOIN pg_catalog.pg_index i ON i.indrelid = r.oid
JOIN pg_catalog.pg_class c ON c.oid = i.indexrelid`

// GetManagedPostgresSchema reads a bounded catalog result with the same value
// shape as a read-only query. It accepts no caller-supplied SQL.
func (c *Client) GetManagedPostgresSchema(ctx context.Context, databaseID string) (ManagedPostgresQueryResponse, error) {
	var out ManagedPostgresQueryResponse
	err := c.do(ctx, http.MethodGet, "/v1/postgres/databases/"+url.PathEscape(databaseID)+"/schema", nil, &out)
	return out, err
}

func (c *Client) GetOrgManagedPostgresSchema(ctx context.Context, organization, databaseID string) (ManagedPostgresQueryResponse, error) {
	var out ManagedPostgresQueryResponse
	err := c.do(ctx, http.MethodGet, "/v1/orgs/"+url.PathEscape(organization)+"/postgres/databases/"+url.PathEscape(databaseID)+"/schema", nil, &out)
	return out, err
}
