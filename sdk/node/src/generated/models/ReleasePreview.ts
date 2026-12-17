/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PreviewBuildLogPage } from './PreviewBuildLogPage.js';
import type { PreviewRequestLookup } from './PreviewRequestLookup.js';
import type { PreviewVerificationResponse } from './PreviewVerificationResponse.js';
import type { ReleasePreviewBuildLogs } from './ReleasePreviewBuildLogs.js';
/**
 * One exact repository or PR preview deployment with its readiness and retained evidence.
 */
export type ReleasePreview = {
  parent_app: string;
  parent_app_id: string;
  preview_app: string;
  preview_app_id: string;
  /**
   * GitHub pull request number with zero reserved for repository-level previews.
   */
  pr_number: number;
  deployment_id: string;
  commit_sha: string;
  /**
   * Pull request head when the preview reuses a deployment built at commit_sha.
   */
  pr_head_sha?: string;
  status: string;
  build_id?: string;
  build_status?: string;
  /**
   * Completion of readiness and any required environment browser check for this deployment. Present for a live deployment.
   */
  readiness?: 'pending' | 'ready' | 'failed' | 'superseded';
  build_logs?: ReleasePreviewBuildLogs;
  build_log_page?: PreviewBuildLogPage;
  verification?: PreviewVerificationResponse;
  /**
   * Exact retained request behind the recorded failed response, when the caller can read its diagnostics.
   */
  failure_request?: PreviewRequestLookup;
};

