/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { EventRoutingImpactExample } from './EventRoutingImpactExample.js';
/**
 * How a proposed subscription set changes matches in the retained production sample.
 */
export type EventRoutingImpactResponse = {
  from: string;
  until: string;
  /**
   * Actual exclusive acceptance cutoff.
   */
  cutoff_at: string;
  examined_count: number;
  /**
   * Total active subscription matches across examined events.
   */
  active_match_count: number;
  /**
   * Total proposed subscription matches across examined events.
   */
  proposed_match_count: number;
  gained_event_count: number;
  lost_event_count: number;
  gain_reasons: Record<string, number>;
  loss_reasons: Record<string, number>;
  examples: Array<EventRoutingImpactExample>;
  /**
   * More retained events fell within the acceptance window than were examined.
   */
  truncated: boolean;
};

