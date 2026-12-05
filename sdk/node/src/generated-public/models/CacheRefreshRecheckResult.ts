/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { CacheSavedCheckGatewayResult } from './CacheSavedCheckGatewayResult.js';
/**
 * Gateway observations for a single route on a refresh receipt.
 */
export type CacheRefreshRecheckResult = {
  receipt_id: string;
  host: string;
  path: string;
  /**
   * The expected version for this single-route inspection.
   */
  expected_content_version: string;
  checked_at: string;
  gateways: Array<CacheSavedCheckGatewayResult>;
};

