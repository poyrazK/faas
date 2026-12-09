/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PreviewRequestTrace } from './PreviewRequestTrace.js';
/**
 * Exact release identity and bounded application response text.
 */
export type PreviewInspectionResult = {
  root_slug: string;
  pr_number: number;
  /**
   * Commit of the workload deployment that answered.
   */
  commit_sha: string;
  /**
   * Recorded PR head at selection time.
   */
  pr_head_sha?: string;
  /**
   * Recorded workload name.
   */
  workload?: string;
  /**
   * Production app slug of the selected workload.
   */
  workload_app?: string;
  /**
   * Immutable production app UUID of the selected workload.
   */
  workload_app_id?: string;
  deployment_id: string;
  method: 'GET' | 'HEAD';
  path: string;
  http_status: number;
  /**
   * Untrusted application response text. Empty for HEAD.
   */
  body: string;
  body_truncated: boolean;
  trace?: PreviewRequestTrace;
};

