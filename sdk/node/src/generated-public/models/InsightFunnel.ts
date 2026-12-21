/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightFunnelBreakdown } from './InsightFunnelBreakdown.js';
import type { InsightFunnelCohortComparison } from './InsightFunnelCohortComparison.js';
import type { InsightFunnelStep } from './InsightFunnelStep.js';
import type { InsightTrendCohort } from './InsightTrendCohort.js';
/**
 * A funnel result with its optional live cohort comparison.
 */
export type InsightFunnel = {
  unit: 'customer' | 'subject';
  window: string;
  by?: string;
  from: string;
  until: string;
  steps: Array<InsightFunnelStep>;
  breakdowns?: Array<InsightFunnelBreakdown>;
  /**
   * The query or primary live cohort reached its account limit.
   */
  truncated: boolean;
  cohort?: InsightTrendCohort;
  comparison?: InsightFunnelCohortComparison;
};

