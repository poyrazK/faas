/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectEnvironmentBackupCheckResponse } from './ProjectEnvironmentBackupCheckResponse.js';
/**
 * The rechecked backup evidence for one environment affected by the schedule.
 */
export type BackupSchedulePromotionEnvironmentCheck = {
  environment: string;
  /**
   * Environment identity from the reviewed plan.
   */
  environment_id: string;
  status: 'ready' | 'blocked' | 'not_applicable' | 'incomplete';
  /**
   * Backup check code or the reason the environment could not be evaluated.
   */
  reason_code: string;
  /**
   * Whether the reviewed database is present in the current complete inventory.
   */
  reviewed_database_bound?: boolean;
  /**
   * Current saved-policy verdict, qualifying archives and blocker follow-ups when available.
   */
  backup_check?: ProjectEnvironmentBackupCheckResponse;
};

