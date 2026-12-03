/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { CacheSavedCheckGatewayResult } from './CacheSavedCheckGatewayResult.js';
/**
 * Gateway observations or a validation problem for one route in the group.
 */
export type CacheRefreshRouteRecheckResult = {
  path: string;
  gateways?: Array<CacheSavedCheckGatewayResult>;
  /**
   * Why Gregale could not check this route when gateway observations are absent.
   */
  detail?: string;
  /**
   * Whether a temporary failure prevented this route from being checked.
   */
  retryable?: boolean;
};

