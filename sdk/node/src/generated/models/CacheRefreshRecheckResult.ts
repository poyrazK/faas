/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { CacheSavedCheckGatewayResult } from './CacheSavedCheckGatewayResult.js';
export type CacheRefreshRecheckResult = {
  receipt_id: string;
  host: string;
  path: string;
  /**
   * The version the receipt verified.
   */
  expected_content_version: string;
  checked_at: string;
  gateways: Array<CacheSavedCheckGatewayResult>;
};

