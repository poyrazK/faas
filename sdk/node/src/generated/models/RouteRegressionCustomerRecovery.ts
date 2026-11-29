/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RouteRegressionIdentityCoverage } from './RouteRegressionIdentityCoverage.js';
/**
 * Whether affected customers recovered after the regression ended.
 */
export type RouteRegressionCustomerRecovery = {
  recovered: number;
  still_affected: number;
  unverified: number;
  coverage?: RouteRegressionIdentityCoverage;
  reason?: 'grouping_changed' | 'window_unavailable';
};

