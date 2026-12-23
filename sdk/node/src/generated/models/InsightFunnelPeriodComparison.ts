/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightFunnel } from './InsightFunnel.js';
import type { InsightFunnelPeriodSegments } from './InsightFunnelPeriodSegments.js';
/**
 * Insight funnel period comparison.
 */
export type InsightFunnelPeriodComparison = {
  current: InsightFunnel;
  previous: InsightFunnel;
  /**
   * Effective entry days per period after applying retention.
   */
  range_days: number;
  requested_range_days: number;
  segments?: InsightFunnelPeriodSegments;
};

