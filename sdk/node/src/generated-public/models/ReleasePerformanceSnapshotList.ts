/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleasePerformanceCaptureStatus } from './ReleasePerformanceCaptureStatus.js';
import type { ReleasePerformancePromotionCapture } from './ReleasePerformancePromotionCapture.js';
import type { ReleasePerformanceRolloutStageCapture } from './ReleasePerformanceRolloutStageCapture.js';
import type { ReleasePerformanceSnapshotSummary } from './ReleasePerformanceSnapshotSummary.js';
/**
 * Paged saved comparisons or rollout stages and promotions, according to the selected view.
 */
export type ReleasePerformanceSnapshotList = {
  snapshots: Array<ReleasePerformanceSnapshotSummary>;
  next_before?: string;
  automatic_capture?: ReleasePerformanceCaptureStatus;
  /**
   * Present in the rollout_stages view. Ordered by recorded start time.
   */
  rollout_stages?: Array<ReleasePerformanceRolloutStageCapture>;
  /**
   * Recorded 100% promotions on this rollout history page.
   */
  promotions?: Array<ReleasePerformancePromotionCapture>;
  /**
   * Cursor for the next rollout history page.
   */
  next_after?: string;
};

