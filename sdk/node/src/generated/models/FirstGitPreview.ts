/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DeploymentResponseCheckResult } from './DeploymentResponseCheckResult.js';
import type { FirstGitNextAction } from './FirstGitNextAction.js';
import type { FirstGitPreviewQuota } from './FirstGitPreviewQuota.js';
import type { FirstGitPreviewSecretEntry } from './FirstGitPreviewSecretEntry.js';
import type { FirstGitProductionActivation } from './FirstGitProductionActivation.js';
import type { FirstGitProductionStage } from './FirstGitProductionStage.js';
import type { PreviewVerificationResponse } from './PreviewVerificationResponse.js';
/**
 * The current first Git preview state, with its exact deployment and recorded response evidence.
 */
export type FirstGitPreview = {
  operation_id?: string;
  status: string;
  pull_request?: string;
  repository_url?: string;
  production?: FirstGitProductionStage;
  activation?: FirstGitProductionActivation;
  quota?: FirstGitPreviewQuota;
  commit_sha: string;
  current_head_sha?: string;
  head_status?: string;
  source_root: string;
  base_branch?: string;
  preview_app_limit?: number;
  framework: string;
  start_command: string;
  /**
   * The start command was confirmed in the plan request rather than read from the repository.
   */
  start_command_pinned?: boolean;
  check_path: string;
  app: string;
  preview_app: string;
  visibility: 'internal' | 'public';
  preview_url?: string;
  review_url?: string;
  missing_keys?: Array<string>;
  secret_entry?: FirstGitPreviewSecretEntry;
  review_expires_at?: string;
  deployment_id?: string;
  deployment_status?: string;
  verification?: DeploymentResponseCheckResult;
  proof?: PreviewVerificationResponse;
  /**
   * When the probe in `verification` ran. The saved `proof` keeps its own `checked_at`.
   */
  verification_checked_at?: string;
  verified: boolean;
  automatic_previews?: boolean;
  repository_previews?: boolean;
  next_actions?: Array<FirstGitNextAction>;
};

