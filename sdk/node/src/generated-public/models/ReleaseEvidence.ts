/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseAutomation } from './ReleaseAutomation.js';
import type { ReleaseComparisonEvidence } from './ReleaseComparisonEvidence.js';
import type { ReleaseGitHubProductionCheck } from './ReleaseGitHubProductionCheck.js';
import type { ReleaseNextAction } from './ReleaseNextAction.js';
import type { ReleasePromotionEvidence } from './ReleasePromotionEvidence.js';
import type { ReleaseStagingEvidence } from './ReleaseStagingEvidence.js';
import type { ReleaseTrafficSnapshot } from './ReleaseTrafficSnapshot.js';
/**
 * Release checks and a separate snapshot of current traffic for a public HTTP app's default production scope.
 */
export type ReleaseEvidence = {
  app: string;
  app_id: string;
  approval_state?: string;
  staging?: ReleaseStagingEvidence;
  current_traffic?: ReleaseTrafficSnapshot;
  promotion?: ReleasePromotionEvidence;
  automation?: ReleaseAutomation;
  github_production_check?: ReleaseGitHubProductionCheck;
  next_action?: ReleaseNextAction;
  comparison_repair?: ReleaseComparisonEvidence;
};

