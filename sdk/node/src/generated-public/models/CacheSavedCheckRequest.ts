/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { CacheInspectRequest } from './CacheInspectRequest.js';
export type CacheSavedCheckRequest = {
  /**
   * The app's active cache rule for this URL.
   */
  rule_id: string;
  inspection: CacheInspectRequest;
};

