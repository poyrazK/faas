/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseRetentionTarget } from './ReleaseRetentionTarget.js';
/**
 * Release retention capture.
 */
export type ReleaseRetentionCapture = {
  activation_id: string;
  segment_index: number;
  follow_up_days: 1 | 3 | 7;
  /**
   * Expected date when all matched accounts finish follow-up.
   */
  ready_at: string;
  status: 'scheduled' | 'ready' | 'unavailable';
  /**
   * Explanation when the comparison could not be saved.
   */
  reason?: string;
  target?: ReleaseRetentionTarget;
};

