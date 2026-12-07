/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PreviewRequestLookup } from './PreviewRequestLookup.js';
import type { PreviewVerificationResponse } from './PreviewVerificationResponse.js';
import type { ReleasePreviewBuildLogs } from './ReleasePreviewBuildLogs.js';
export type ReleasePreview = {
  parent_app: string;
  parent_app_id: string;
  preview_app: string;
  preview_app_id: string;
  pr_number: number;
  deployment_id: string;
  commit_sha: string;
  status: string;
  build_id?: string;
  build_status?: string;
  build_logs?: ReleasePreviewBuildLogs;
  verification?: PreviewVerificationResponse;
  /**
   * Exact retained request behind the recorded failed response, when the caller can read its diagnostics.
   */
  failure_request?: PreviewRequestLookup;
};

