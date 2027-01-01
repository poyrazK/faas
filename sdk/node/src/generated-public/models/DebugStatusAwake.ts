/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * How much of the last day the app had an instance awake (running, not paused, frozen or parked), from per-second guest samples. Present once the measurements cover the whole window. Shown where Gregale has released memory warnings to the account.
 */
export type DebugStatusAwake = {
  percent: number;
  window_hours: number;
  /**
   * Instance awake seconds by why the app was awake, each instance counted on its own: requests, cpu (its own CPU kept it from pausing), net (its own traffic did), pausable (idle and pausing), not_paused (its pause setting keeps it running).
   */
  reasons?: Record<string, number>;
  /**
   * What kept the app awake, when it was awake at least 90% of the window for a reason other than pausing. Absent for workers.
   */
  reason?: 'requests' | 'cpu' | 'net' | 'not_paused';
  /**
   * What would let the app sleep; the same text the app health sleep check gives.
   */
  advice?: string;
};

