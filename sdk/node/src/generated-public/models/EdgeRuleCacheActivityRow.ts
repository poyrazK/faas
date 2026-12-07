/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { EdgeRuleCacheWakeReasons } from './EdgeRuleCacheWakeReasons.js';
/**
 * Cache outcomes, origin requests, and app wakes attributed to a single cache rule.
 */
export type EdgeRuleCacheActivityRow = {
  /**
   * Public GET requests eligible for this cache rule.
   */
  eligible_gets?: number;
  /**
   * App wakes admitted by eligible GET requests.
   */
  route_wakes?: number;
  route_wake_reasons?: EdgeRuleCacheWakeReasons;
  /**
   * Responses stored after a normal app wake.
   */
  wake_refilled?: number;
  /**
   * Refill opportunities that left the existing cache entry as it was.
   */
  wake_refill_skipped?: number;
  /**
   * Origin GETs attempted by refill after a wake.
   */
  wake_refill_origin_requests?: number;
  /**
   * Distinct refilled responses observed serving a visitor while fresh.
   */
  wake_refill_used?: number;
  rule_id: string;
  edge_responses: number;
  /**
   * Requests dispatched to the app, including retries and background refreshes.
   */
  origin_requests: number;
  /**
   * Background refresh admissions with a scheduler wake ID.
   */
  refresh_wakes: number;
  bypass_credentials: number;
  bypass_request: number;
};

