/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RetentionAlertSegment } from './RetentionAlertSegment.js';
/**
 * Entry-event property breakdown saved at the time of the breach. Positive effects add to the overall drop.
 */
export type RetentionAlertSegments = {
  property: string;
  /**
   * Fraction of overall retention lost from changes in return rates within segments.
   */
  within_segment: number;
  /**
   * Fraction of overall retention lost from changes in the share of eligible units in each segment.
   */
  cohort_mix: number;
  rows: Array<RetentionAlertSegment>;
};

