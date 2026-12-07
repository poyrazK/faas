/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProductionRolloutHistoryEntry } from './ProductionRolloutHistoryEntry.js';
import type { ReleaseTrafficSnapshot } from './ReleaseTrafficSnapshot.js';
export type ProductionRolloutHistory = {
  /**
   * Production app slug.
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

