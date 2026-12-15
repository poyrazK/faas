/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresMigrationWriterCase } from './PostgresMigrationWriterCase.js';
/**
 * Evidence that the reviewed migration is compatible with the configured writer cases.
 */
export type PostgresMigrationWriterCompatibility = {
  status: 'not_configured' | 'pending' | 'blocked' | 'passed' | 'failed' | 'incomplete';
  code: string;
  /**
   * Repository-relative migration file.
   */
  path: string;
  /**
   * Repository-relative writer fixture.
   */
  fixture_path: string;
  /**
   * Separate managed writer rehearsal.
   */
  run_id?: string;
  /**
   * PostgreSQL major tested by the writer attempt.
   */
  postgres_major?: number;
  cases?: Array<PostgresMigrationWriterCase>;
};

