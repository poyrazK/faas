import { readFile } from 'node:fs/promises';
import { database, transaction } from './database.js';

try {
  const schema = await readFile(new URL('./schema.sql', import.meta.url), 'utf8');
  await database(process.env.MIGRATION_DATABASE_URL)(db => transaction(db, async () => {
    await db.query('SELECT pg_advisory_xact_lock(70238418)');
    await db.query(schema);
  }));
} catch {
  console.error('Web Watch migration failed. Check the migration binding and schema permissions.');
  process.exitCode = 1;
}
