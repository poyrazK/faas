import pg from 'pg'
import { limits } from './config.mjs'

// Live index inventory for `gregale data-api insights` (ADR-20261130200000).
// Only the owner's server key reads it, through apid's MCP data route. It is
// catalog structure only: table and index names, key columns, the access
// method, uniqueness, whether an index is partial, and the planner's row
// estimate and on-disk size. Never predicates, expressions or data.
export const indexesPath = '/__gregale/indexes'

// One inventory reads the catalog at a time, on one connection of its own:
// requests that arrive while it runs share its answer, so owner reads never
// open more than one connection beside the engine pool.
let inFlight = null

export function readIndexes(connection, snapshot, maxTables = limits.indexesMaxTables) {
  if (!inFlight) inFlight = readCatalog(connection, snapshot, maxTables).finally(() => { inFlight = null })
  return inFlight
}

async function readCatalog(connection, snapshot, maxTables) {
  const tables = snapshot?.tables ?? []
  const client = new pg.Client({ connectionString: connection, connectionTimeoutMillis: limits.queryMs, query_timeout: limits.queryMs })
  await client.connect()
  try {
    await client.query('BEGIN READ ONLY')
    await client.query("SELECT set_config('statement_timeout',$1,true)", [String(limits.queryMs)])
    const rows = (await client.query(`SELECT n.nspname AS schema, c.relname AS name,
        greatest(c.reltuples, 0)::bigint AS rows, pg_total_relation_size(c.oid) AS size_bytes,
        coalesce((SELECT json_agg(json_build_object('name', ic.relname, 'method', am.amname,
            'unique', i.indisunique, 'primary', i.indisprimary, 'partial', i.indpred IS NOT NULL,
            'columns', ARRAY(SELECT CASE WHEN k.attnum = 0 THEN '' ELSE a.attname::text END
              FROM unnest(i.indkey::int2[]) WITH ORDINALITY k(attnum, ord)
              LEFT JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum = k.attnum
              WHERE k.ord <= i.indnkeyatts ORDER BY k.ord)) ORDER BY ic.relname)
          FROM pg_index i JOIN pg_class ic ON ic.oid = i.indexrelid JOIN pg_am am ON am.oid = ic.relam
          WHERE i.indrelid = c.oid AND i.indisvalid), '[]'::json) AS indexes
      FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
      JOIN unnest($1::text[], $2::text[]) AS exposed(schema, name) ON exposed.schema = n.nspname AND exposed.name = c.relname
      WHERE c.relkind IN ('r', 'p')
      ORDER BY 1, 2 LIMIT $3`, [tables.map(table => table.schema), tables.map(table => table.name), maxTables + 1])).rows
    await client.query('COMMIT')
    return { version: 1, truncated: rows.length > maxTables, tables: rows.slice(0, maxTables)
      .map(row => ({ schema: row.schema, name: row.name, rows: Number(row.rows), size_bytes: Number(row.size_bytes), indexes: row.indexes })) }
  } finally { await client.end() }
}
