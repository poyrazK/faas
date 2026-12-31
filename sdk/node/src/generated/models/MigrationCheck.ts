/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { MigrationRisk } from './MigrationRisk.js';
/**
 * The new SQL migrations of a source and the risks found in them.
 */
export type MigrationCheck = {
  deployment_id: string;
  status: 'clear' | 'risky' | 'first_release' | 'no_baseline' | 'no_migrations' | 'unavailable' | 'not_checked';
  /**
   * The app's migration_check when it was deployed.
   */
  policy?: 'warn' | 'block';
  /**
   * The release that was serving.
   */
  baseline_deployment_id?: string;
  /**
   * SQL migrations in the source.
   */
  migrations: number;
  /**
   * Migrations the serving release did not have.
   */
  new_migrations: Array<string>;
  risks: Array<MigrationRisk>;
  /**
   * More new migrations or risks were found than are listed.
   */
  truncated?: boolean;
  /**
   * New migrations that could not be read as PostgreSQL.
   */
  unread: Array<string>;
  /**
   * The deploy was told to go on with its risks.
   */
  accepted?: boolean;
  /**
   * Why there is nothing to show.
   */
  note?: string;
  checked_at?: string;
};

