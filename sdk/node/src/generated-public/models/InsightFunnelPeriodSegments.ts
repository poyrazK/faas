/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightFunnelPeriodSegment } from './InsightFunnelPeriodSegment.js';
import type { InsightFunnelSegmentImpact } from './InsightFunnelSegmentImpact.js';
/**
 * Insight funnel period segments.
 */
export type InsightFunnelPeriodSegments = {
  property: string;
  rows: Array<InsightFunnelPeriodSegment>;
  impact?: InsightFunnelSegmentImpact;
};

