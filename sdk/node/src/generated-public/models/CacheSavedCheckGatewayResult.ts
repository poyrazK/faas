/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { CacheInspectResult } from './CacheInspectResult.js';
/**
 * The response from one gateway or its unavailable status.
 */
export type CacheSavedCheckGatewayResult = {
  /**
   * When Gregale recorded this gateway observation.
   */
  checked_at: string;
  /**
   * Whether the gateway returned a valid inspection response.
   */
  responded: boolean;
  result: CacheInspectResult;
};

