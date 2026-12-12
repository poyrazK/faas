/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresMigrationSmoke } from './PostgresMigrationSmoke.js';
/**
 * Sanitized managed rehearsal evidence with exact commit identities and temporary database cleanup state.
 */
export type PostgresMigrationRehearsal = {
  run_id: string;
  app_id: string;
  source_database_id: string;
  /**
   * Reserved ID for the temporary database.
   */
  database_id: string;
  base_sha: string;
  head_sha: string;
  status: 'queued' | 'running' | 'passed' | 'failed' | 'expired';
  /**
   * Current or final rehearsal step.
   */
  step: string;
  /**
   * PostgreSQL major of the database that executed the rehearsal.
   */
  tested_postgres_major?: number;
  code?: string;
  sqlstate?: string;
  base_smoke?: PostgresMigrationSmoke;
  head_smoke?: PostgresMigrationSmoke;
  created_at: string;
  /**
   * Deadline for execution of the temporary rehearsal.
   */
  expires_at: string;
  /**
   * When cleanup completed.
   */
  cleaned_at?: string;
};

