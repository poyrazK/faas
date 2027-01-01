/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightImportEvent } from './InsightImportEvent.js';
/**
 * One numbered batch of an import's events.
 */
export type InsightImportBatchRequest = {
  batch: number;
  /**
   * Only the last batch may be empty.
   */
  events: Array<InsightImportEvent>;
  /**
   * Completes the import.
   */
  last?: boolean;
};

