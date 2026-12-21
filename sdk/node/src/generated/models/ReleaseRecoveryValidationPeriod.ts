/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Release recovery validation period.
 */
export type ReleaseRecoveryValidationPeriod = {
  from: string;
  until: string;
  entrants: number;
  /**
   * Accounts that reached the step before the one they missed.
   */
  reached_step: number;
  /**
   * Accounts that completed the missed step in the conversion window.
   */
  completed: number;
  /**
   * Accounts whose next event matched the original drop-off path (in ReleaseRecoveryValidationPeriod).
   */
  hit_path: number;
};

