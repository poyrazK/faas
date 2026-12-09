/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ComparisonCanaryAbortReceipt } from './ComparisonCanaryAbortReceipt.js';
import type { ComparisonCanaryAdvanceReceipt } from './ComparisonCanaryAdvanceReceipt.js';
import type { ComparisonCanaryHealth } from './ComparisonCanaryHealth.js';
import type { ComparisonCanaryVerification } from './ComparisonCanaryVerification.js';
/**
 * Guarded production rollout progress for an approved comparison repair.
 */
export type ComparisonRepairRollout = {
  preset: 'balanced';
  status: string;
  step: number;
  total_steps: number;
  traffic_percent: number;
  predecessor_deployment_id: string;
  check?: ComparisonCanaryVerification;
  abort?: ComparisonCanaryAbortReceipt;
  health?: ComparisonCanaryHealth;
  advances?: Array<ComparisonCanaryAdvanceReceipt>;
};

