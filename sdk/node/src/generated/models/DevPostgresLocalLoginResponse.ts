/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A local login on a developer database. The URLs are returned once.
 */
export type DevPostgresLocalLoginResponse = {
  id: string;
  database_id: string;
  expires_at: string;
  /**
   * A read_write login, as the session app's DATABASE_URL.
   */
  database_url: string;
  /**
   * A login that can change the schema, as the session app's MIGRATION_DATABASE_URL.
   */
  migration_database_url: string;
};

