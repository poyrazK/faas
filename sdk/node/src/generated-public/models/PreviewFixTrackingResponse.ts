/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The tracked fix revision and current verification of the original preview failure.
 */
export type PreviewFixTrackingResponse = {
  preview: string;
  failed_deployment_id: string;
  fix_commit_sha: string;
  fix_deployment_id?: string;
  status: 'waiting_for_deployment' | 'deployment_selected' | 'preview_closed';
  /**
   * Present when automatic publication was approved.
   */
  publication_status?: 'waiting_for_verification' | 'verification_unavailable' | 'queued' | 'retry_available' | 'published' | 'superseded';
  /**
   * Confirmed GitHub check link once the comparison is published.
   */
  github_check_url?: string;
};

