/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightFunnelPeriodSegmentCounts } from './InsightFunnelPeriodSegmentCounts.js';
import type { InsightFunnelSegmentFilter } from './InsightFunnelSegmentFilter.js';
import type { InsightFunnelSegmentImpact } from './InsightFunnelSegmentImpact.js';
/**
 * Insight funnel period segment.
 */
export type InsightFunnelPeriodSegment = {
  filter: InsightFunnelSegmentFilter;
  current: InsightFunnelPeriodSegmentCounts;
  previous: InsightFunnelPeriodSegmentCounts;
  impact?: InsightFunnelSegmentImpact;
};

