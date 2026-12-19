/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ManagedPostgresRestoreDrillRun } from './ManagedPostgresRestoreDrillRun.js';
import type { ManagedPostgresRestoreDrillScheduleUpdatePreview } from './ManagedPostgresRestoreDrillScheduleUpdatePreview.js';
import type { ManagedPostgresRestoreDrillScheduleVerification } from './ManagedPostgresRestoreDrillScheduleVerification.js';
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
  /**
   * Current configuration revision of the enabled schedule.
   */
  schedule_revision?: string;
  /**
   * Names of the configured row checks in request order.
   */
  check_names?: Array<string>;
  /**
   * Latest attempt for the active revision with row checks and the current source data.
   */
  last_scheduled_attempt?: ManagedPostgresRestoreDrillRun;
  update_preview?: ManagedPostgresRestoreDrillScheduleUpdatePreview;
  update_verification?: ManagedPostgresRestoreDrillScheduleVerification;
};

