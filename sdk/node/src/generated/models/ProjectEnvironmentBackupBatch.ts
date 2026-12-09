/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectEnvironmentBackupBatchItem } from './ProjectEnvironmentBackupBatchItem.js';
import type { ProjectEnvironmentBackupBatchPlan } from './ProjectEnvironmentBackupBatchPlan.js';
import type { ProjectEnvironmentBackupBatchProgress } from './ProjectEnvironmentBackupBatchProgress.js';
import type { ProjectEnvironmentBackupCheckResponse } from './ProjectEnvironmentBackupCheckResponse.js';
/**
 * The saved plan and progress receipt for a backup batch.
 */
export type ProjectEnvironmentBackupBatch = {
  plan: ProjectEnvironmentBackupBatchPlan;
  state: 'running' | 'awaiting_resume' | 'waiting' | 'finished' | 'blocked';
  code?: string;
  created_at: string;
  finished_at?: string;
  items: Array<ProjectEnvironmentBackupBatchItem>;
  backup_check?: ProjectEnvironmentBackupCheckResponse;
  progress?: ProjectEnvironmentBackupBatchProgress;
};

