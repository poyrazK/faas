/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { CacheRefreshRouteRecheckResult } from './CacheRefreshRouteRecheckResult.js';
/**
 * Cache observations for every route on a grouped refresh receipt.
 */
export type CacheRefreshGroupRecheckResult = {
  receipt_id: string;
  host: string;
  /**
   * The version the receipt verified.
   */
  expected_content_version: string;
  checked_at: string;
  routes: Array<CacheRefreshRouteRecheckResult>;
};

