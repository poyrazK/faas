/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseDiffContractEvidence } from './ReleaseDiffContractEvidence.js';
import type { ReleaseDiffContractFinding } from './ReleaseDiffContractFinding.js';
/**
 * Declared HTTP contract changes for the exact selected deployment pair.
 */
export type ReleaseDiffAPIContract = {
  status: 'complete' | 'partial' | 'unavailable';
  request_status: 'complete' | 'partial' | 'unavailable';
  baseline: ReleaseDiffContractEvidence;
  target: ReleaseDiffContractEvidence;
  breaking: Array<ReleaseDiffContractFinding>;
  additions: Array<ReleaseDiffContractFinding>;
  unknowns: Array<ReleaseDiffContractFinding>;
  breaking_count: number;
  addition_count: number;
  unknown_count: number;
  /**
   * At least one list shows only its first 100 findings. Counts include the findings omitted from these lists.
   */
  truncated?: boolean;
};

