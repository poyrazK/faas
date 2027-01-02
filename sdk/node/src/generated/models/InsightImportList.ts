/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightImport } from './InsightImport.js';
import type { InsightImportAllowance } from './InsightImportAllowance.js';
import type { InsightImportNames } from './InsightImportNames.js';
/**
 * An environment's event history imports, newest first.
 */
export type InsightImportList = {
  imports: Array<InsightImport>;
  allowance: InsightImportAllowance;
  /**
   * The earliest event time an import can hold now.
   */
  earliest: string;
  names: InsightImportNames;
};

