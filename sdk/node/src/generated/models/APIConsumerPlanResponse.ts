/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { APIConsumerPlanRouteLimit } from './APIConsumerPlanRouteLimit.js';
/**
 * Named consumer plan with enforcement limits.
 */
export type APIConsumerPlanResponse = {
  id: string;
  app_id: string;
  name: string;
  max_requests_per_minute: number;
  max_units_per_month: number;
  /**
   * The plan's usage alert thresholds, ascending; empty means no alerts.
   */
  alert_thresholds_percent: Array<number>;
  /**
   * The plan's per-route caps keyed by route label; empty means none.
   */
  route_limits: Record<string, APIConsumerPlanRouteLimit>;
  /**
   * Seats per consumer team; omitted means 1, a single user.
   */
  max_members?: number;
  created_at: string;
  updated_at: string;
};

