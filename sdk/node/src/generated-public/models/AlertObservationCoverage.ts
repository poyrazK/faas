/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AlertObservationSkipCount } from './AlertObservationSkipCount.js';
/**
 * Live Observe only coverage for the current observation session over the preceding 24 hours.
 */
export type AlertObservationCoverage = {
  /**
   * Expected checks for the active session time at the evaluator cadence.
   */
  expected?: number;
  /**
   * Expected checks with no recorded attempt.
   */
  missed?: number;
  /**
   * Recorded checks including skipped checks.
   */
  attempted: number;
  /**
   * Checks that evaluated the condition.
   */
  completed: number;
  /**
   * Recorded skips grouped by reason.
   */
  skipped?: Array<AlertObservationSkipCount>;
  /**
   * Most recent recorded check for this observation even if older than 24 hours.
   */
  last_checked_at?: string;
};

