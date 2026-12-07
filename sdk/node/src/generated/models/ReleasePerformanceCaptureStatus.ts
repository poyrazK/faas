/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleasePerformanceEvidenceStatus } from './ReleasePerformanceEvidenceStatus.js';
/**
 * Automatic capture state for a verified full traffic handoff.
 */
export type ReleasePerformanceCaptureStatus = {
  status: 'waiting_for_telemetry' | 'pending_capture' | 'captured' | 'telemetry_expired' | 'unavailable';
  handoff_at?: string;
  /**
   * Earliest capture time after the target window settles.
   */
  ready_at?: string;
  /**
   * Saved snapshot ID when captured.
   */
  snapshot_id?: string;
  evidence_status?: ReleasePerformanceEvidenceStatus;
};

