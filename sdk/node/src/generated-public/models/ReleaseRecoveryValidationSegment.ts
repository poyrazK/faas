/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightFunnelSegmentFilter } from './InsightFunnelSegmentFilter.js';
import type { ReleaseRecoveryValidationSegmentCounts } from './ReleaseRecoveryValidationSegmentCounts.js';
/**
 * Release recovery validation segment.
 */
export type ReleaseRecoveryValidationSegment = {
  filter: InsightFunnelSegmentFilter;
  before: ReleaseRecoveryValidationSegmentCounts;
  after: ReleaseRecoveryValidationSegmentCounts;
  /**
   * After minus before drop-off rate in percentage points when both rates are defined. Positive values indicate increased drop-off.
   */
  drop_off_change_pp?: number;
};

