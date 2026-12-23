/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightEventPoint } from './InsightEventPoint.js';
import type { InsightEventPropertySeries } from './InsightEventPropertySeries.js';
import type { InsightTrendCohort } from './InsightTrendCohort.js';
/**
 * A product analytics event series.
 */
export type InsightEventSeries = {
  event: string;
  unit: 'customer' | 'subject';
  interval: 'hour' | 'day' | 'week';
  by?: string;
  from: string;
  until: string;
  points: Array<InsightEventPoint>;
  property_keys?: Array<string>;
  /**
   * Literal property value series. The points field still counts all matching events and distinct units independently.
   */
  property_series?: Array<InsightEventPropertySeries>;
  cohort?: InsightTrendCohort;
};

