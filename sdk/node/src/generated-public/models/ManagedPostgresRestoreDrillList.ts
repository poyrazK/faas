/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ManagedPostgresRestoreDrillRun } from './ManagedPostgresRestoreDrillRun.js';
/**
 * A page of restore drill attempts ordered by creation time and run ID descending.
 */
export type ManagedPostgresRestoreDrillList = {
  source_database_id: string;
  items: Array<ManagedPostgresRestoreDrillRun>;
  /**
   * Use this value to continue when more attempts are available.
   */
  next_cursor?: string;
};

