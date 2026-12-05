/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleasePerformanceCaptureSource } from './ReleasePerformanceCaptureSource.js';
import type { ReleasePerformanceEvidenceStatus } from './ReleasePerformanceEvidenceStatus.js';
/**
 * Identifiers, timestamps, and capture details for one saved performance comparison.
 */
export type ReleasePerformanceSnapshotSummary = {
  id: string;
  baseline_deployment_id: string;
  target_deployment_id: string;
  observed_at: string;
  saved_at: string;
  /**
   * Recorded stage ID for an automatic canary-stage snapshot.
   */
  rollout_stage_id?: string;
  /**
   * Recorded promotion ID for an automatic 100% traffic snapshot.
   */
  promotion_id?: string;
  capture_source?: ReleasePerformanceCaptureSource;
  evidence_status?: ReleasePerformanceEvidenceStatus;
};

