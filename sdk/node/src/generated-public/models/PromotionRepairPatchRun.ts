/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The validation run tying a repair proposal to its tested source and evidence.
 */
export type PromotionRepairPatchRun = {
  id: string;
  app: string;
  promotion_attempt_id: string;
  path: string;
  failed_commit: string;
  base_commit: string;
  patch_sha256?: string;
  passing_commit?: string;
  passing_deployment_id?: string;
  failed_request_id?: string;
  status: 'queued' | 'running' | 'verified' | 'failed';
  baseline_http_status?: number;
  fixed_http_status?: number;
  tested_source_tree?: string;
  failure_code?: string;
  /**
   * Expiration of retained publishable changes.
   */
  publication_expires_at?: string;
};

