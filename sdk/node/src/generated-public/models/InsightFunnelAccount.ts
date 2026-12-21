/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightFunnelAccountEvent } from './InsightFunnelAccountEvent.js';
import type { InsightFunnelFollowingEvent } from './InsightFunnelFollowingEvent.js';
/**
 * Insight funnel account.
 */
export type InsightFunnelAccount = {
  customer_id: string;
  name?: string;
  external_ref?: string;
  breakdown?: string;
  window_ends_at: string;
  events: Array<InsightFunnelAccountEvent>;
  /**
   * Time in milliseconds from the preceding matched step when sorted by slowest.
   */
  elapsed_ms?: number;
  next_event?: InsightFunnelFollowingEvent;
};

