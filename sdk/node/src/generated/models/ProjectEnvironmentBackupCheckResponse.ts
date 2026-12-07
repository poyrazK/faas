/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectEnvironmentBackupAlert } from './ProjectEnvironmentBackupAlert.js';
import type { ProjectEnvironmentBackupBatchFollowUp } from './ProjectEnvironmentBackupBatchFollowUp.js';
import type { ProjectEnvironmentBackupDatabase } from './ProjectEnvironmentBackupDatabase.js';
import type { ProjectEnvironmentBackupNextStep } from './ProjectEnvironmentBackupNextStep.js';
import type { ProjectEnvironmentBackupWorkload } from './ProjectEnvironmentBackupWorkload.js';
import type { ProjectPromotionBackupPolicy } from './ProjectPromotionBackupPolicy.js';
/**
 * Backup evidence and policy verdicts for an environment's live PostgreSQL bindings.
 */
export type ProjectEnvironmentBackupCheckResponse = {
  project_slug: string;
  project_id: string;
  environment: string;
  environment_id: string;
  evaluated_at: string;
  inventory_complete: boolean;
  status: 'ready' | 'blocked' | 'not_applicable' | 'incomplete';
  code: string;
  max_age_seconds: number;
  max_age_source: 'policy' | 'explicit';
  fresh_until?: string;
  seconds_remaining?: number;
  first_expiring_database_id?: string;
  next_steps?: Array<ProjectEnvironmentBackupNextStep>;
  active_alert?: ProjectEnvironmentBackupAlert;
  batch_follow_up?: ProjectEnvironmentBackupBatchFollowUp;
  /**
   * Early batch preview for multiple passing backups whose next scheduled start is at or after expiry.
   */
  proactive_batch_follow_up?: ProjectEnvironmentBackupBatchFollowUp;
  policy?: ProjectPromotionBackupPolicy;
  /**
   * Destination workload identities accounted for in the snapshot.
   */
  workloads: Array<ProjectEnvironmentBackupWorkload>;
  databases: Array<ProjectEnvironmentBackupDatabase>;
};

