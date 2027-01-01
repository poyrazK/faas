/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectEnvironmentDeletionResource } from './ProjectEnvironmentDeletionResource.js';
/**
 * Managed data that deleting the environment permanently removes. Returned only for include=deletion.
 */
export type ProjectEnvironmentDeletionPlan = {
  /**
   * Set for a branch, whose own copies of databases and buckets are deleted with it.
   */
  branch_copies?: boolean;
  databases: Array<ProjectEnvironmentDeletionResource>;
  buckets: Array<ProjectEnvironmentDeletionResource>;
};

