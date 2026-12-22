/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightFunnelRequest } from './InsightFunnelRequest.js';
/**
 * Insight funnel period request.
 */
export type InsightFunnelPeriodRequest = {
  /**
   * Steps, filters, conversion window, and optional single live cohort. The server supplies the entry dates.
   */
  funnel: InsightFunnelRequest;
  /**
   * Requested entry days per period.
   */
  range_days: number;
  /**
   * Optional event property on the matched entry event.
   */
  segment_property?: string;
};

