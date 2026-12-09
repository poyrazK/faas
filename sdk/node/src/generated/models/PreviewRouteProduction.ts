/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DeploymentPromotionReceipt } from './DeploymentPromotionReceipt.js';
import type { RollbackOperation } from './RollbackOperation.js';
import type { SavedPreviewRollout } from './SavedPreviewRollout.js';
import type { StagedPreviewRoute } from './StagedPreviewRoute.js';
/**
 * Production serving evidence associated with the verified preview route.
 */
export type PreviewRouteProduction = {
  pull_request_url?: string;
  check_id?: string;
  promotion?: DeploymentPromotionReceipt;
  rollback?: RollbackOperation;
  merge_commit_sha: string;
  deployment_id?: string;
  can_check: boolean;
  check?: StagedPreviewRoute;
  saved_rollout?: SavedPreviewRollout;
  promotion_review_url?: string;
};

