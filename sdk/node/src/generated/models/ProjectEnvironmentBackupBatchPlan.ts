/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectEnvironmentBackupBatchDatabase } from './ProjectEnvironmentBackupBatchDatabase.js';
import type { ProjectEnvironmentBackupWorkload } from './ProjectEnvironmentBackupWorkload.js';
import type { ProjectPromotionBackupPolicy } from './ProjectPromotionBackupPolicy.js';
export type ProjectEnvironmentBackupBatchPlan = {
  batch_id: string;
  plan_digest: string;
  project_slug: string;
  project_id: string;
  environment: string;
  environment_id: string;
  policy: ProjectPromotionBackupPolicy;
  workloads: Array<ProjectEnvironmentBackupWorkload>;
  databases: Array<ProjectEnvironmentBackupBatchDatabase>;
};

