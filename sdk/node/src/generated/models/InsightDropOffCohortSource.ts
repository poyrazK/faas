/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightFunnelRequest } from './InsightFunnelRequest.js';
/**
 * Insight drop off cohort source.
 */
export type InsightDropOffCohortSource = {
  /**
   * Funnel definition with the explicit from and until from its drop-off report.
   */
  funnel: InsightFunnelRequest;
  funnel_name?: string;
  /**
   * One-based step with a following funnel step.
   */
  step: number;
  /**
   * An empty string identifies no subsequent event. '(other)' identifies the grouped remainder.
   */
  event: string;
};

