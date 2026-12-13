/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RouteHealthFinding } from './RouteHealthFinding.js';
/**
 * One observed tenant or API consumer, compared independently with the same route thresholds and windows. Sparse or one-sided evidence is unknown.
 */
export type RouteCustomerHealthCohort = {
  /**
   * Present only when customer_details=true. Identity names and external references are excluded.
   */
  customer_id?: string;
  /**
   * Distinct identified end users (keyed digests of the JWT subject) on exact candidate request rows. A lower bound: collapsed rows and requests without a verified subject name no user. Omitted when zero.
   */
  users?: number;
  /**
   * Of users, those with at least one candidate 5xx. A lower bound. Omitted when zero.
   */
  affected_users?: number;
  health: RouteHealthFinding;
};

