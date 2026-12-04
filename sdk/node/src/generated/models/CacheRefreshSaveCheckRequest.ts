/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { CacheSavedCheckVersionConfirmation } from './CacheSavedCheckVersionConfirmation.js';
/**
 * Selection and optional version confirmation for saving a published route.
 */
export type CacheRefreshSaveCheckRequest = {
  /**
   * The exact path from the receipt to store as a saved check.
   */
  path: string;
  confirm_update?: CacheSavedCheckVersionConfirmation;
};

