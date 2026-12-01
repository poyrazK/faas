/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * SQL-only rehearsal plan. The request body accepts at most 1 MiB, with up to 32 migrations and 256 KiB of SQL across all fields.
 */
export type PostgresMigrationRehearsalRequest = {
  /**
   * Caller-generated canonical UUID reused when retrying the same plan.
   */
  attempt_id: string;
  /**
   * Managed database whose app migration binding authorizes the rehearsal.
   */
  source_database_id: string;
  base_sha: string;
  head_sha: string;
  base_migrations: Array<string>;
  /**
   * Synthetic fixtures applied after the base migrations.
   */
  fixture_sql: string;
  /**
   * Added candidate migrations.
   */
  head_migrations?: any[] | null;
  /**
   * Base runtime query that must return one true boolean.
   */
  base_smoke_sql: string;
  /**
   * Candidate runtime query that must return one true boolean.
   */
  head_smoke_sql: string;
};

