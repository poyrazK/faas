/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AppReleaseReview } from './AppReleaseReview.js';
import type { EventLossPromotionPolicy } from './EventLossPromotionPolicy.js';
import type { MCPReadinessExpectation } from './MCPReadinessExpectation.js';
import type { ProductionRepairVerificationTarget } from './ProductionRepairVerificationTarget.js';
import type { StagedPreviewPromotion } from './StagedPreviewPromotion.js';
/**
 * Body for PATCH /v1/deployments/{id}/traffic. Optionally require a particular live sibling to remain the sole 100% serving deployment when the update commits.
 */
export type UpdateDeploymentTrafficRequest = {
  staged_preview_route?: StagedPreviewPromotion;
  /**
   * Optional retained-event loss check for a 100% production promotion.
   */
  event_loss_policy?: EventLossPromotionPolicy;
  /**
   * Atomically require this release review at promotion. Requires 100% traffic and expected_serving_deployment_id. Default production also requires a promotion attempt ID and the exact latest candidate. Protected targets require their approval workflow.
   */
  expected_review?: AppReleaseReview;
  /**
   * Per-deployment traffic-split weight. 0 = no traffic (used during rollback). 100 = sole live deployment.
   */
  traffic_percent: number;
  /**
   * Optional 32-hex or dashed deployment id. An explicit empty string requires no live sibling with positive traffic, for guarded first deployment promotion. If the condition changes at the transaction boundary, the update returns 409 traffic_serving_changed without changing traffic.
   */
  expected_serving_deployment_id?: string;
  /**
   * Optional split the change was planned from: every live release in the deployment's environment with positive traffic, keyed by deployment id, mapped to its percent (1-100, summing to 100, at most 100 releases). If the split differs at the transaction boundary, the update returns 409 traffic_serving_changed without changing traffic. Cannot be combined with expected_serving_deployment_id or expected_review.
   */
  expected_traffic?: Record<string, number>;
  expected_mcp_readiness?: MCPReadinessExpectation;
  /**
   * Optional account-wide stored MCP policy condition, checked in the traffic transaction. Changed overlapping JWT rules return 409 mcp_access_policy_changed without changing traffic. When account_revision is supplied, the transaction also requires the unchanged account revision and fresh replay from every currently registered serving gateway. Gateway evidence is a database snapshot at admission, not runtime authorization or a lease on fleet membership.
   */
  expected_mcp_access_policy?: {
    /**
     * Reviewed HTTPS MCP endpoint without credentials, query or fragment.
     */
    resource: string;
    /**
     * Optional audited account edge-rule revision. Returns 409 mcp_account_revision_changed, mcp_gateway_evidence_unavailable, mcp_gateway_evidence_stale, or mcp_gateway_replay_pending when the transaction cannot admit promotion.
     */
    account_revision?: number;
    /**
     * Version 1 SHA-256 fingerprint returned by gregale mcp access audit.
     */
    fingerprint: string;
  };
  /**
   * Queue the registered regression repair's original GET after this reviewed default production promotion commits. Requires from_incident and the exact approved pull request and fix commit.
   */
  incident_repair?: ProductionRepairVerificationTarget;
  /**
   * Required comparison, fix commit, and verified preview deployment for a reviewed comparison repair promotion.
   */
  comparison_repair?: ProductionRepairVerificationTarget;
  /**
   * Queue the original GET for a registered failed-promotion repair. Requires from_promotion, the exact repair pull request and fix commit, and its verified preview deployment.
   */
  promotion_repair?: ProductionRepairVerificationTarget;
};

