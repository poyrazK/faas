/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PreviewVerificationResponse } from './PreviewVerificationResponse.js';
/**
 * Result of a required HTTP check bound to one preview workload deployment and its verification contract.
 */
export type PreviewWorkloadVerification = {
  workload: string;
  parent_app: string;
  preview: string;
  deployment_id: string;
  /**
   * Source commit of the selected deployment.
   */
  commit_sha: string;
  contract_sha256: string;
  status: 'pending' | 'verified' | 'failed' | 'unavailable';
  result?: PreviewVerificationResponse;
};

