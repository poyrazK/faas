/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AppReleaseReview } from './AppReleaseReview.js';
import type { ComparisonCanaryAbortGuard } from './ComparisonCanaryAbortGuard.js';
/**
 * Body for POST /v1/apps/{slug}/rollouts/recover. Closed-set `action` ∈ {advance, promote, abort}; `reason` is the operator-supplied free-text captured into the deployment_audit row's data payload.
 */
export type RecoverRolloutRequest = {
  expected_review?: AppReleaseReview;
  /**
   * The recovery action. `advance` requires the rollout to be stuck (>30 min in the same canary step); `promote` short-circuits the rollout to 100% / complete; `abort` flips rollout_state='aborted'.
   */
  action: 'advance' | 'promote' | 'abort';
  /**
   * Operator-supplied reason (≤1024 chars). Lands verbatim in the deployment_audit row's data payload under the `reason` key.
   */
  reason?: string;
  /**
   * Exact active canary or service rollout to abort. Requires action abort and expected_predecessor_deployment_id; both are checked in the recovery transaction.
   */
  deployment_id?: string;
  /**
   * Exact older live predecessor in the candidate scope. Canary recovery requires positive serving weight; a service handoff also accepts its retained zero-weight predecessor. Required with deployment_id. Enforced binding policies check this exact recipient before routing can change.
   */
  expected_predecessor_deployment_id?: string;
  /**
   * For advance and promote: the canary step the caller observed. The recovery is refused with canary_step_conflict when the running canary is at another step, and with 404 when no canary is running. Not allowed with abort or deployment_id.
   */
  expected_step?: number;
  comparison_abort?: ComparisonCanaryAbortGuard;
};

