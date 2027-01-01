/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RequestAnalyticsTelemetryGap } from './RequestAnalyticsTelemetryGap.js';
import type { RequestAnalyticsTimeseriesPoint } from './RequestAnalyticsTimeseriesPoint.js';
import type { RequestAnalyticsTimeseriesSeries } from './RequestAnalyticsTimeseriesSeries.js';
import type { RequestAnalyticsWindowTotals } from './RequestAnalyticsWindowTotals.js';
/**
 * Zero-filled UTC request analytics for
 * `GET /v1/apps/{slug}/analytics/timeseries`. The effective window is
 * half-open [from, until) and bounded by plan retention.
 *
 */
export type RequestAnalyticsTimeseriesResponse = {
  slug: string;
  /**
   * Exact bounded route-label filter when a route-level series was requested.
   */
  route?: string;
  /**
   * Exact method filter when a route-level series was requested.
   */
  method?: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE' | 'HEAD' | 'OPTIONS' | 'OTHER';
  /**
   * Effective series lookback after retention clamping.
   */
  since: string;
  /**
   * First instant represented by the series.
   */
  from: string;
  /**
   * Exclusive end instant represented by the series.
   */
  until: string;
  /**
   * Indicates the series start was limited by plan retention.
   */
  window_clamped: boolean;
  /**
   * UTC bucket size.
   */
  bucket: '1h' | '5m';
  points: Array<RequestAnalyticsTimeseriesPoint>;
  /**
   * Included for an ungrouped series with a filter.
   */
  window_totals?: RequestAnalyticsWindowTotals;
  group_by?: 'route' | 'country' | 'referrer_host' | 'ua_family' | 'status' | 'status_class' | 'consumer_id';
  /**
   * The `status` filter the series was read with (a code or a class); absent when the series counts every status.
   */
  status?: string;
  /**
   * The `country` filter the series was read with, if any.
   */
  country?: string;
  /**
   * The `consumer_id` filter the series was read with, if any.
   */
  consumer_id?: string;
  /**
   * Requests of the series window whose country or consumer was not kept; the filtered series can be short by up to this many. Absent when it is zero.
   */
  unlisted_requests?: number;
  series?: Array<RequestAnalyticsTimeseriesSeries>;
  /**
   * UTC time when the series response was assembled.
   */
  as_of: string;
  /**
   * Same as on the analytics overview: true when every gateway delivered the series window, judged up to two minutes before `as_of`.
   */
  telemetry_complete?: boolean;
  /**
   * Why requests in the series window may be missing. Empty or absent when the window is complete.
   */
  telemetry_gaps?: Array<RequestAnalyticsTelemetryGap>;
};

