/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One reason a customer health score lost points, with the points it cost and the observed value.
 */
export type CustomerHealthReason = {
  /**
   * Stable reason code.
   */
  code: 'usage_down' | 'errors_worse' | 'open_issues' | 'limits_hit' | 'invoice_overdue' | 'trial_ending' | 'suspended';
  /**
   * Points the reason cost.
   */
  points: number;
  /**
   * The value behind it: a drop in percent, a count, or days left.
   */
  observed?: number;
};

