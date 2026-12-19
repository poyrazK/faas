/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightFunnelRequest } from './InsightFunnelRequest.js';
/**
 * Insight funnel drop off request.
 */
export type InsightFunnelDropOffRequest = {
  funnel: InsightFunnelRequest;
  /**
   * One-based funnel step with a following step.
   */
  step: number;
  /**
   * Event key from a returned path. An empty string selects accounts without a subsequent event. Omit to request the summary alone.
   */
  accounts_for?: string;
  /**
   * Account cursor for the requested path.
   */
  after?: string;
};

