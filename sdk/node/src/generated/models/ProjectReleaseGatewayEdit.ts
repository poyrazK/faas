/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectReleaseGatewayRollout } from './ProjectReleaseGatewayRollout.js';
/**
 * Metadata from a recorded app-owned rule mutation.
 */
export type ProjectReleaseGatewayEdit = {
  id: string;
  app_id: string;
  app_slug: string;
  rule_id: string;
  operation: 'created' | 'updated' | 'deleted';
  recorded_at: string;
  /**
   * Links this edit to a committed app rule-set change in policy_batches.
   */
  policy_batch_id?: string;
  rollout?: ProjectReleaseGatewayRollout;
};

