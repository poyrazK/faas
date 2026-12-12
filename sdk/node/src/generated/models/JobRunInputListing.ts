/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A prefix run's listing.
 */
export type JobRunInputListing = {
  uri: string;
  status: 'listing' | 'listed' | 'empty' | 'failed' | 'cancelled';
  listed: number;
  selected: number;
  skipped_existing: number;
  tasks: number;
  per_task: number;
  /**
   * Objects are pinned to the version listed.
   */
  versioned: boolean;
  incremental?: boolean;
  listed_at?: string;
  error_code?: 'job_prefix_too_large' | 'job_prefix_too_many_tasks' | 'input_listing_failed' | 'job_prefix_unavailable';
  error_detail?: string;
};

