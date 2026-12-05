/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { EventRecoveryJob } from './EventRecoveryJob.js';
import type { ReleaseEventRecoveryJob } from './ReleaseEventRecoveryJob.js';
/**
 * Newest retained event recovery jobs for the release, including approved routing incident backfills.
 */
export type ReleaseEventRecoveryStatus = {
  jobs: Array<ReleaseEventRecoveryJob>;
  /**
   * More retained jobs exist for this deployment.
   */
  truncated?: boolean;
  execution_jobs?: Array<EventRecoveryJob>;
  /**
   * More retained execution recovery jobs exist for this deployment.
   */
  executions_truncated?: boolean;
};

