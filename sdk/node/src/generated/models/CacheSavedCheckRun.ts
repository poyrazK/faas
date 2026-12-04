/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { CacheInspectResult } from './CacheInspectResult.js';
import type { CacheSavedCheckGatewayResult } from './CacheSavedCheckGatewayResult.js';
/**
 * The result of one inspection of a saved URL, including its expected version.
 */
export type CacheSavedCheckRun = {
  /**
   * When the inspection started.
   */
  checked_at: string;
  result?: CacheInspectResult;
  /**
   * The saved hostname or rule is no longer valid.
   */
  needs_update?: boolean;
  /**
   * Why the inspection could not complete.
   */
  detail?: string;
  /**
   * Observations in serving gateway roster order for an all-gateway run.
   */
  gateways?: Array<CacheSavedCheckGatewayResult>;
  /**
   * The expected version when this inspection started, when configured.
   */
  expected_content_version?: string;
};

