/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightImport } from './InsightImport.js';
import type { InsightImportDropped } from './InsightImportDropped.js';
/**
 * The import after a batch.
 */
export type InsightImportBatchResult = {
  import: InsightImport;
  accepted: number;
  dropped: InsightImportDropped;
  /**
   * The import already held the batch; nothing was added.
   */
  replayed: boolean;
};

