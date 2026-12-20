/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightTrendSettings } from './InsightTrendSettings.js';
/**
 * A saved events insight: the event series query and the measure its value totals.
 */
export type InsightEventsQuery = {
  event: string;
  where?: Record<string, string>;
  /**
   * Weekly buckets require trend.
   */
  interval?: 'day' | 'hour' | 'week';
  unit?: 'customer' | 'subject';
  /**
   * Breakdown of the series: flag:KEY or property:KEY.
   */
  by?: string;
  /**
   * What the insight's value totals.
   */
  measure?: 'events' | 'value';
  trend?: InsightTrendSettings;
};

