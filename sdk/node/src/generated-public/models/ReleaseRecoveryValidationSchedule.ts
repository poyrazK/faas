/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Release recovery validation schedule.
 */
export type ReleaseRecoveryValidationSchedule = {
  status: 'scheduled' | 'ready' | 'unavailable';
  /**
   * Earliest time the post-fix conversion window is complete.
   */
  ready_at?: string;
  /**
   * Reason a scheduled comparison could not finish.
   */
  reason?: string;
};

