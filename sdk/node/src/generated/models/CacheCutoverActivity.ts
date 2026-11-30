/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Sampled gateway estimates for eligible GET responses in the first minute after a production cache cutover.
 */
export type CacheCutoverActivity = {
  state: 'collecting' | 'estimated' | 'unavailable';
  eligible_gets?: number;
  fresh_hits?: number;
  app_wakes?: number;
};

