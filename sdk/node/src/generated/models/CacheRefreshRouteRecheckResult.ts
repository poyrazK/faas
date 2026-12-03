/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { CacheSavedCheckGatewayResult } from './CacheSavedCheckGatewayResult.js';
export type CacheRefreshRouteRecheckResult = {
  path: string;
  gateways?: Array<CacheSavedCheckGatewayResult>;
  /**
   * Why Gregale could not check this route when gateway observations are absent.
   */
  detail?: string;
};

