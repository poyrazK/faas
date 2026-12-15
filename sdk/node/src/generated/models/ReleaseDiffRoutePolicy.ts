/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseDiffRoutePolicyChange } from './ReleaseDiffRoutePolicyChange.js';
import type { ReleaseDiffRoutePolicyEvidence } from './ReleaseDiffRoutePolicyEvidence.js';
/**
 * A redacted comparison of the app-owned gateway rules captured for the selected deployments.
 */
export type ReleaseDiffRoutePolicy = {
  status: 'complete' | 'partial' | 'unavailable';
  baseline: ReleaseDiffRoutePolicyEvidence;
  target: ReleaseDiffRoutePolicyEvidence;
  changes: Array<ReleaseDiffRoutePolicyChange>;
  /**
   * Total changed rules including omitted entries.
   */
  change_count: number;
  /**
   * Rules whose settings could only be partially compared.
   */
  unknown_count: number;
  /**
   * Only the first 100 rule changes are included.
   */
  truncated?: boolean;
};

