/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightImportEvent } from './InsightImportEvent.js';
import type { InsightImportIdentity } from './InsightImportIdentity.js';
/**
 * One numbered batch of an import's events.
 */
export type InsightImportBatchRequest = {
  batch: number;
  /**
   * Only the last batch may be empty.
   */
  events: Array<InsightImportEvent>;
  identities?: Array<InsightImportIdentity>;
  /**
   * Completes the import.
   */
  last?: boolean;
};

