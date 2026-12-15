/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectEnvironmentBackupWorkload } from './ProjectEnvironmentBackupWorkload.js';
/**
 * The first backup's measured headroom for an affected environment.
 */
export type ProjectBackupScheduleFirstRunEnvironment = {
  environment: string;
  environment_id: string;
  workloads: Array<ProjectEnvironmentBackupWorkload>;
  policy_revision: number;
  /**
   * Freshness deadline recorded in the reviewed plan.
   */
  fresh_until?: string;
  projected_headroom_seconds?: number;
  /**
   * Signed time from successful verification completion to the reviewed deadline.
   */
  actual_headroom_seconds?: number;
};

