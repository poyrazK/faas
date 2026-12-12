/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ComparisonRepairRollout } from './ComparisonRepairRollout.js';
import type { PromotionServingVerification } from './PromotionServingVerification.js';
import type { ReleaseTrafficSnapshot } from './ReleaseTrafficSnapshot.js';
/**
 * A production rollout linked to an existing preview route comparison.
 */
export type SavedPreviewRollout = {
  path: string;
  status: string;
  rollout: ComparisonRepairRollout;
  current_traffic?: ReleaseTrafficSnapshot;
  verification?: PromotionServingVerification;
};

