/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { GitHubPushActionsRun } from './GitHubPushActionsRun.js';
import type { GitHubPushProduction } from './GitHubPushProduction.js';
import type { GitHubPushReleaseCheck } from './GitHubPushReleaseCheck.js';
import type { PromotionServingVerification } from './PromotionServingVerification.js';
/**
 * The release and Actions evidence associated with one exact GitHub push.
 */
export type GitHubPushRelease = {
  app: string;
  app_id: string;
  repository: string;
  commit_sha: string;
  branch: string;
  status: string;
  /**
   * Whether this snapshot ends the push watch.
   */
  terminal: boolean;
  message: string;
  delivery_status?: string;
  skip_reason?: string;
  deployment_id?: string;
  deployment_status?: string;
  build_id?: string;
  build_status?: string;
  /**
   * Exact native deployments when the commit and branch have multiple matches.
   */
  deployment_ids?: Array<string>;
  http_check?: GitHubPushReleaseCheck;
  current_production?: GitHubPushProduction;
  /**
   * Whether the selected release can be verified on the canonical public URL.
   */
  production_check_available?: boolean;
  production_proof?: PromotionServingVerification;
  actions_run?: GitHubPushActionsRun;
  ci_run?: GitHubPushActionsRun;
};

