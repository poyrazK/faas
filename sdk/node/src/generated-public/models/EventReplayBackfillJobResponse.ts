/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { EventRecoveryExecutionSummary } from './EventRecoveryExecutionSummary.js';
import type { EventReplayBackfillProgress } from './EventReplayBackfillProgress.js';
/**
 * Progress and immutable selection details for one durable event backfill.
 */
export type EventReplayBackfillJobResponse = {
  /**
   * Rolled-back deployment whose recovery approved this job.
   */
  release_deployment_id?: string;
  execution?: EventRecoveryExecutionSummary;
  id: string;
  app_slug: string;
  consumer_kind: 'application' | 'workflow';
  /**
   * Workflow name for workflow jobs.
   */
  workflow_name?: string;
  /**
   * Fingerprint of the captured workflow recipient definition for workflow jobs.
   */
  workflow_revision?: string;
  /**
   * Ordinary subscription ID for application jobs.
   */
  subscription_id?: string;
  /**
   * Fingerprint of the subscription declaration snapshotted when an application job was created.
   */
  subscription_revision?: string;
  from: string;
  until: string;
  /**
   * Fixed exclusive acceptance cutoff.
   */
  cutoff_at: string;
  /**
   * Account-wide earliest event surviving when the job was created; does not establish complete coverage.
   */
  earliest_retained_at?: string;
  /**
   * Always false; retained receipts are not an archive.
   */
  history_complete: boolean;
  duplicate_policy: 'skip_existing';
  /**
   * cancelled: ended by a cancel request. expired: no progress for 24 hours. failed: processing failed ten times in a row; see last_failure.
   */
  state: 'running' | 'completed' | 'completed_with_failures' | 'cancelled' | 'expired' | 'failed';
  /**
   * Class of the most recent processing failure while the job backs off or after it failed.
   */
  last_failure?: 'conflict' | 'invalid_job' | 'timeout' | 'internal';
  /**
   * Whether the retained range has been fully examined.
   */
  scan_complete: boolean;
  progress: EventReplayBackfillProgress;
  created_at: string;
  updated_at: string;
  completed_at?: string;
};

