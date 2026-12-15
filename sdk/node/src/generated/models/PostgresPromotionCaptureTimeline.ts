/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresPromotionTimelineCall } from './PostgresPromotionTimelineCall.js';
import type { PostgresPromotionTimelineSnapshot } from './PostgresPromotionTimelineSnapshot.js';
/**
 * Saved timeline availability for an exact promotion.
 */
export type PostgresPromotionCaptureTimeline = {
  snapshot: PostgresPromotionTimelineSnapshot;
  /**
   * Exact tool call when a saved timeline is available.
   */
  follow_up?: PostgresPromotionTimelineCall;
};

