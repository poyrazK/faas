import pg from 'pg';

// No open pool or sockets across Gregale checkpoints. Each operation closes
// its connection before returning, including the failure path.
export function database(connectionString) {
  const url = new URL(connectionString);
  if (!['postgres:', 'postgresql:'].includes(url.protocol)) throw Error('Expected PostgreSQL');
  const ssl = url.searchParams.get('sslmode') !== 'disable';
  url.searchParams.delete('sslmode');
  for (const key of url.searchParams.keys()) {
    if (/^(ssl|uselibpqcompat)/i.test(key)) throw Error('Unexpected TLS override');
  }
  return async function withDB(fn) {
    const client = new pg.Client({
      connectionString: url.href, ssl: ssl && { rejectUnauthorized: true },
      connectionTimeoutMillis: 4000, statement_timeout: 4000, query_timeout: 5000,
    });
    client.on('error', () => console.error('PostgreSQL connection lost'));
    try {
      await client.connect();
      return await fn(client);
    } finally {
      await client.end();
    }
  };
}

export async function transaction(db, fn) {
  await db.query('BEGIN');
  try {
    const result = await fn();
    await db.query('COMMIT');
    return result;
  } catch (err) {
    await db.query('ROLLBACK');
    throw err;
  }
}
