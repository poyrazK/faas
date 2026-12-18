/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresQueryComparisonRow } from './PostgresQueryComparisonRow.js';
import type { PostgresQueryComparisonWindow } from './PostgresQueryComparisonWindow.js';
/**
 * A comparison of ranked query fingerprints using matched database windows.
 */
export type PostgresQueryComparison = {
  schema_version: number;
  verdict: string;
  code: string;
  next_step?: string;
  before: PostgresQueryComparisonWindow;
  after: PostgresQueryComparisonWindow;
  queries: Array<PostgresQueryComparisonRow>;
};

