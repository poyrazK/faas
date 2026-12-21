/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightTrendPeriodSeries } from './InsightTrendPeriodSeries.js';
/**
 * Insight trend period comparison.
 */
export type InsightTrendPeriodComparison = {
  current: InsightTrendPeriodSeries;
  previous: InsightTrendPeriodSeries;
  /**
   * Number of complete buckets in each window.
   */
  buckets: number;
  requested_buckets: number;
};

