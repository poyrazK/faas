/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Confirms a retry of eligible routing failures in the selected incident recovery job.
 */
export type ReleaseEventRoutingRecoveryRetryRequest = {
  job_id: string;
  /**
   * Exact receipt acceptance ID as a decimal string.
   */
  acceptance_id: string;
  /**
   * Original acceptance timestamp with its recorded precision.
   */
  expected_accepted_at: string;
  /**
   * Failed routing generation as a decimal string.
   */
  expected_generation: string;
  /**
   * Save the confirmed retry if the active backfill limit is reached. Defaults to false.
   */
  defer_on_capacity?: boolean;
};

