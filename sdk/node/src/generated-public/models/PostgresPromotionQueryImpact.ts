/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresObservationWindow } from './PostgresObservationWindow.js';
import type { PostgresPromotionQueryCaptureMetadata } from './PostgresPromotionQueryCaptureMetadata.js';
import type { PostgresQueryComparison } from './PostgresQueryComparison.js';
/**
 * The observed query change between the preceding and promoted releases.
 */
export type PostgresPromotionQueryImpact = {
  scope: 'database_wide';
  promotion_id?: string;
  status: 'compared' | 'insufficient_evidence';
  code: string;
  next_action?: string;
  previous_release_id?: string;
  target_release_id?: string;
  cutover_at?: string;
  before?: PostgresObservationWindow;
  after?: PostgresObservationWindow;
  comparison?: PostgresQueryComparison;
  /**
   * Earliest time to check for more comparison evidence.
   */
  retry_at?: string;
  capture?: PostgresPromotionQueryCaptureMetadata;
};

