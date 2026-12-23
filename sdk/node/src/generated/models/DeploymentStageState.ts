/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DeploymentBuildDependencyGate } from './DeploymentBuildDependencyGate.js';
import type { DeploymentCheckPolicy } from './DeploymentCheckPolicy.js';
import type { DeploymentDependencyGate } from './DeploymentDependencyGate.js';
import type { DeploymentHostingVerification } from './DeploymentHostingVerification.js';
import type { DeploymentRetryIntent } from './DeploymentRetryIntent.js';
import type { DeploymentStageHistoryEntry } from './DeploymentStageHistoryEntry.js';
import type { FirstGitProductionTracking } from './FirstGitProductionTracking.js';
import type { PreviewBrowserCheck } from './PreviewBrowserCheck.js';
import type { PreviewVerificationResponse } from './PreviewVerificationResponse.js';
import type { PromotionServingVerification } from './PromotionServingVerification.js';
import type { StagedPreviewRoute } from './StagedPreviewRoute.js';
/**
 * Customer-visible deployment stage progress. `current` is the open stage, or an empty string once the deployment is live, failed or cancelled and that stage has moved into `history`.
 */
export type DeploymentStageState = {
  current: '' | 'source_download' | 'dependency_restore' | 'image_build' | 'security_scan' | 'snapshot_prepare' | 'readiness';
  /**
   * Start of the open stage. Null or absent when no stage is open, and on legacy rows created before stage timing.
   */
  current_started_at?: string | null;
  /**
   * Closed stages, oldest first. Writers keep the most recent 64 (MaxStageHistory).
   */
  history: Array<DeploymentStageHistoryEntry>;
  /**
   * Stage a retry asked to resume from. Present only on retry deployments, which always restart at source_download.
   */
  retry_requested_stage?: 'source_download' | 'dependency_restore' | 'image_build' | 'security_scan' | 'snapshot_prepare' | 'readiness';
  /**
   * Why a retry restarted from source_download rather than retry_requested_stage.
   */
  retry_restart_reason?: string;
  retry_intent?: DeploymentRetryIntent;
  dependency_gate?: DeploymentDependencyGate;
  build_dependency_gate?: DeploymentBuildDependencyGate;
  hosting_verification?: DeploymentHostingVerification;
  /**
   * Digest of the verification contract selected for a PR preview.
   */
  preview_response_contract_sha256?: string;
  /**
   * Private repository preview that supplied this staged production build.
   */
  first_git_production_preview_id?: string;
  first_git_production_proof?: PreviewVerificationResponse;
  /**
   * Deadline for resuming an accepted first production stage whose build has not queued.
   */
  first_git_production_resume_until?: string;
  first_git_production_tracking?: FirstGitProductionTracking;
  /**
   * Saved state of the exact first release activation and its public response check.
   */
  first_git_production_activation?: {
    account_id: string;
    app_id: string;
    app_slug: string;
    deployment_id: string;
    commit_sha: string;
    path: string;
    url: string;
    status: 'pending' | 'verified' | 'withdrawn' | 'superseded';
    accepted_at: string;
    next_check_at: string;
    proof?: PromotionServingVerification;
  };
  /**
   * Exact deployment and cache mode selected when this rebuild was accepted.
   */
  rebuild?: {
    original_deployment_id: string;
    cache_mode: 'reuse' | 'bypass';
  };
  preview_verification?: PreviewVerificationResponse;
  /**
   * Response verification receipts for pull request heads that reused this deployment.
   */
  preview_verifications_by_head?: Record<string, PreviewVerificationResponse>;
  /**
   * Failed preview deployment associated with this fix.
   */
  preview_fix_failed_deployment_id?: string;
  /**
   * Publication attempt and status of the preview fix comparison.
   */
  preview_fix_publication?: {
    status?: string;
    attempt_id?: string;
    github_check_url?: string;
    published_at?: string;
  };
  /**
   * Publication records keyed by the captured request pair.
   */
  preview_route_publications?: Record<string, Record<string, any>>;
  /**
   * Revision of the set of preview route publication records.
   */
  preview_route_check_generation?: number;
  /**
   * Recorded route checks keyed by the captured request pair.
   */
  staged_preview_route_checks?: Record<string, {
    attempt_id: string;
    result: StagedPreviewRoute;
  }>;
  /**
   * Deployment serving before this production candidate staged.
   */
  staged_predecessor_deployment_id?: string;
  /**
   * Application response path required for this staged production candidate.
   */
  staged_response_path?: string;
  /**
   * Whether the staged release uses the recorded verification workflow.
   */
  staged_verification_workflow?: boolean;
  /**
   * Check-policy revision captured for the staged release.
   */
  staged_check_policy_revision?: number;
  /**
   * GitHub Actions requirement captured for this staged release.
   */
  staged_github_check?: {
    selector?: string;
    repository: string;
    repository_id: number;
    installation_id: number;
    branch: string;
    deployment_scoped?: boolean;
    deployment_selector?: string;
    policy?: DeploymentCheckPolicy;
  };
  /**
   * Repository-relative Playwright spec required before this candidate receives traffic.
   */
  staged_browser_check_spec?: string;
  staged_browser_check?: PreviewBrowserCheck;
};

