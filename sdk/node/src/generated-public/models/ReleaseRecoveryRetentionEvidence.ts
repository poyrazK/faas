/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightFunnelSegmentFilter } from './InsightFunnelSegmentFilter.js';
import type { InsightStepRequest } from './InsightStepRequest.js';
import type { ReleaseRecoveryRetentionGroup } from './ReleaseRecoveryRetentionGroup.js';
/**
 * Release recovery retention evidence.
 */
export type ReleaseRecoveryRetentionEvidence = {
  release_id?: string;
  segment: InsightFunnelSegmentFilter;
  /**
   * Drop-off path from the saved validation. An empty string means no following event.
   */
  path: string;
  return: InsightStepRequest;
  follow_up_days: 1 | 3 | 7;
  as_of: string;
  before: ReleaseRecoveryRetentionGroup;
  after: ReleaseRecoveryRetentionGroup;
  /**
   * Affected accounts present in both groups.
   */
  overlap: number;
  /**
   * After minus before in percentage points once both groups have complete follow-up and a rate.
   */
  gap_pp?: number;
  /**
   * At least one pre-fix follow-up window reaches the fix activation.
   */
  before_crosses_fix: boolean;
  /**
   * Indicates that the baseline entry window allows every baseline account to complete follow-up before activation. Earlier snapshots may omit this field.
   */
  full_pre_fix_baseline?: boolean;
};

