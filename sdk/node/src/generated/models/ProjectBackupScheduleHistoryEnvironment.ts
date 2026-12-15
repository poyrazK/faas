/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectEnvironmentBackupWorkload } from './ProjectEnvironmentBackupWorkload.js';
/**
 * Environment and workload identities captured by the review.
 */
export type ProjectBackupScheduleHistoryEnvironment = {
  environment: string;
  environment_id: string;
  workloads: Array<ProjectEnvironmentBackupWorkload>;
};

