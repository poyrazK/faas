/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Sample requests that took one execution path during a regression.
 */
export type RouteRegressionPathSample = {
  path: 'warm' | 'snapshot_restore' | 'fresh_boot' | 'unknown';
  requests: number;
  over_budget: number;
};

