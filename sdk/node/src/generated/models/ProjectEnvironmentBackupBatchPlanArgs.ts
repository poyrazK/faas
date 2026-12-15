/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The project and environment inputs used to inspect backup freshness.
 */
export type ProjectEnvironmentBackupBatchPlanArgs = {
  project: string;
  environment: string;
  /**
   * Include passing backups eligible for early refresh.
   */
  include_at_risk?: boolean;
};

