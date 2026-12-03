/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { CacheInspectRequest } from './CacheInspectRequest.js';
import type { CacheSavedCheckRun } from './CacheSavedCheckRun.js';
/**
 * A saved cache inspection and its most recent recorded observation.
 */
export type CacheSavedCheck = {
  id: string;
  /**
   * The app's cache rule selected when the check was saved.
   */
  rule_id: string;
  inspection: CacheInspectRequest;
  last_run?: CacheSavedCheckRun;
  /**
   * The version to verify in future runs, when configured.
   */
  expected_content_version?: string;
};

