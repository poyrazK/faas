/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightFunnelSegmentFilter } from './InsightFunnelSegmentFilter.js';
/**
 * Saved fix comparison behind this cohort. The parent funnel range contains the post-fix entry window.
 */
export type InsightFixValidationCohortSource = {
  review_id: string;
  recovery_id: string;
  activation_id: string;
  release_id?: string;
  segment: InsightFunnelSegmentFilter;
  /**
   * Saved comparison cutoff after the conversion window.
   */
  observation_until: string;
};

