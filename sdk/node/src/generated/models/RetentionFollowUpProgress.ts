/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Retention follow up progress.
 */
export type RetentionFollowUpProgress = {
  /**
   * Inclusive start at the time the alert fired.
   */
  from: string;
  /**
   * Exclusive end of the follow-up window (in RetentionFollowUpProgress).
   */
  until: string;
  observed_until: string;
  status: 'observing' | 'complete' | 'unavailable';
  /**
   * Accounts captured when the cohort was saved.
   */
  accounts: number;
  /**
   * Saved accounts still available for measurement.
   */
  available?: number;
  /**
   * Unique saved accounts that matched the original return event in the window.
   */
  returned?: number;
  /**
   * When the worker saved the immutable closeout result.
   */
  finalized_at?: string;
  /**
   * Optional return rate target in basis points (in RetentionFollowUpProgress).
   */
  target_return_rate_bps?: number;
  /**
   * Assessment against the original cohort size. Present after a follow-up with a target closes.
   */
  target_verdict?: 'target_met' | 'target_missed' | 'unavailable';
};

