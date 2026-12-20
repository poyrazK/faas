/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightEventSeries } from './InsightEventSeries.js';
import type { InsightFunnel } from './InsightFunnel.js';
import type { InsightRetention } from './InsightRetention.js';
import type { InsightTrendPeriodComparison } from './InsightTrendPeriodComparison.js';
/**
 * One run of a saved insight.
 */
export type SavedInsightResult = {
  key: string;
  kind: 'events' | 'funnel' | 'retention';
  /**
   * For event ratios, the first event total divided by the second over the effective lookback. Absent for a zero denominator, a funnel without entrants, or retention before a period has ended.
   */
  value?: number;
  from: string;
  until: string;
  events?: InsightEventSeries;
  comparison_events?: InsightEventSeries;
  funnel?: InsightFunnel;
  retention?: InsightRetention;
  period_comparison?: InsightTrendPeriodComparison;
};

