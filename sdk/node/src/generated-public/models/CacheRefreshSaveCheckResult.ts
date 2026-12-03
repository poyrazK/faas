/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { CacheSavedCheck } from './CacheSavedCheck.js';
export type CacheRefreshSaveCheckResult = {
  check: CacheSavedCheck;
  /**
   * When true, compare and explicitly confirm an update to the returned check.
   */
  confirmation_required: boolean;
};

