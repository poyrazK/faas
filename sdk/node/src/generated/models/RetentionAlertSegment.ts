/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RetentionAlertSegmentCounts } from './RetentionAlertSegmentCounts.js';
/**
 * Retention alert segment.
 */
export type RetentionAlertSegment = {
  kind: 'value' | 'missing' | 'other';
  /**
   * The literal entry-event property value for a value row.
   */
  value?: string;
  current: RetentionAlertSegmentCounts;
  previous: RetentionAlertSegmentCounts;
  /**
   * The segment's contribution to the overall drop as a fraction.
   */
  contribution: number;
  /**
   * The contribution from the change in the segment's return rate.
   */
  within_segment: number;
  /**
   * The contribution from the change in the segment's share of eligible units.
   */
  cohort_mix: number;
};

