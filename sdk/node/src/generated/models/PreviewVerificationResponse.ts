/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PreviewVerificationDiagnostics } from './PreviewVerificationDiagnostics.js';
/**
 * The response check recorded against a specific preview deployment and commit.
 */
export type PreviewVerificationResponse = {
  root_slug: string;
  commit_sha: string;
  deployment_id: string;
  http_status: number;
  verified: boolean;
  checked_at: string;
  /**
   * Signed-in dashboard link to the exact deployment after a successful check.
   */
  review_url?: string;
  /**
   * Checked application path when it has no query parameters.
   */
  checked_path?: string;
  diagnostics?: PreviewVerificationDiagnostics;
};

