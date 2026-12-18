/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProductionRolloutHistoryEntry } from './ProductionRolloutHistoryEntry.js';
import type { ReleaseTrafficSnapshot } from './ReleaseTrafficSnapshot.js';
/**
 * A page of saved production rollout attempts for an app.
 */
export type ProductionRolloutHistory = {
  /**
   * App slug whose recorded production rollouts are listed.
   */
  app: string;
  app_id: string;
  scope: 'default';
  items: Array<ProductionRolloutHistoryEntry>;
  current_traffic?: ReleaseTrafficSnapshot;
  /**
   * Cursor for the next page of older rollout attempts.
   */
  next_before?: string;
};

