/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PreviewConfigurationReport } from './PreviewConfigurationReport.js';
import type { PreviewEnvironmentFailure } from './PreviewEnvironmentFailure.js';
import type { PreviewVerificationResponse } from './PreviewVerificationResponse.js';
import type { PreviewWorkloadVerification } from './PreviewWorkloadVerification.js';
/**
 * Read-only diagnosis for the recorded PR head.
 */
export type PreviewEnvironmentDiagnosis = {
  commit_sha: string;
  phase: 'building' | 'live' | 'failed' | 'closed';
  verification_status: 'pending' | 'verified' | 'failed' | 'unavailable';
  verification?: PreviewVerificationResponse;
  /**
   * Required native HTTP checks for the selected deployments in a multi-workload PR preview.
   */
  workload_verifications?: Array<PreviewWorkloadVerification>;
  configuration_preflight?: PreviewConfigurationReport;
  failure?: PreviewEnvironmentFailure;
  next_action?: string;
};

