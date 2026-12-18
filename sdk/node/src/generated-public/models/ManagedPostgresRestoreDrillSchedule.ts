/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ManagedPostgresRestoreDrillRun } from './ManagedPostgresRestoreDrillRun.js';
/**
 * The recurring drill configuration, next slot and latest successful check.
 */
export type ManagedPostgresRestoreDrillSchedule = {
  source_database_id: string;
  enabled: boolean;
  status: 'disabled' | 'scheduled' | 'blocked';
  code: string;
  next_action: string;
  billing: 'standard_branch_usage';
  every_seconds?: number;
  expect_table?: string;
  next_due_at?: string;
  retry_at?: string;
  last_run_id?: string;
  /**
   * Latest passing SQL check for the current source data identity from either a manual or a scheduled drill.
   */
  last_success?: ManagedPostgresRestoreDrillRun;
};

