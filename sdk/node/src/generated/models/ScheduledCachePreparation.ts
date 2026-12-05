/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Prepare a saved GET route group for a scheduled cutover to all traffic.
 */
export type ScheduledCachePreparation = {
  /**
   * Exact version of the saved enabled cache plan. Omit when turning preparation off.
   */
  plan_version?: string;
  /**
   * Hold the release and notify its selected channels, continue with regular refresh, or remove preparation from this schedule.
   */
  failure_policy?: 'hold' | 'regular_refresh' | 'off';
  /**
   * Allow a bounded start of the exact candidate shortly before this schedule is due. Starting it can incur compute usage.
   */
  start_candidate?: boolean;
};

