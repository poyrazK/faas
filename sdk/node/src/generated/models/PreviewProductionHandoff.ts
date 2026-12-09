/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PreviewProductionCandidate } from './PreviewProductionCandidate.js';
/**
 * A verified preview and its proposed production release handoff.
 */
export type PreviewProductionHandoff = {
  review_url?: string;
  preview_retired?: boolean;
  preview: string;
  app: string;
  app_id: string;
  repository: string;
  pr_number: number;
  preview_commit_sha: string;
  preview_deployment_id?: string;
  preview_verified_at?: string;
  preview_browser_check_id?: string;
  production_branch?: string;
  merge_commit_sha?: string;
  status: string;
  summary: string;
  candidate?: PreviewProductionCandidate;
  /**
   * The requested verification_path has a retained passing check for the exact preview release.
   */
  preview_verification_path_matches?: boolean;
};

