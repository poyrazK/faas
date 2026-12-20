/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Selects the returned segment using the same property on the matched funnel entry event.
 */
export type InsightFunnelSegmentFilter = {
  property: string;
  kind: 'value' | 'missing' | 'other';
  /**
   * Exact value for the value kind.
   */
  value?: string;
  /**
   * Explicit segment values excluded from the other bucket.
   */
  exclude_values?: Array<string>;
};

