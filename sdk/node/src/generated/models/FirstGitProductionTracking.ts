/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { GitHubPushRelease } from './GitHubPushRelease.js';
import type { PromotionServingVerification } from './PromotionServingVerification.js';
/**
 * The saved production tracking review, repository binding, or exact push and response evidence.
 */
export type FirstGitProductionTracking = {
  status: 'review_required' | 'tracking';
  app: string;
  /**
   * GitHub repository in owner/name form.
   */
  repository: string;
  branch: string;
  head_sha: string;
  /**
   * Commit that was serving when tracking was reviewed.
   */
  serving_commit_sha: string;
  activation_deployment_id: string;
  production_url: string;
  review_token?: string;
  review_expires_at?: string;
  binding_id?: string;
  enabled_at?: string;
  release?: GitHubPushRelease;
  public_proof?: PromotionServingVerification;
};

