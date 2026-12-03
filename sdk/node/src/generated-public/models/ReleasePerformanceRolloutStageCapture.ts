/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DebugCompareRolloutStage } from './DebugCompareRolloutStage.js';
import type { ReleasePerformanceEvidenceStatus } from './ReleasePerformanceEvidenceStatus.js';
/**
 * Capture progress and saved comparison, when available, for a recorded canary stage.
 */
export type ReleasePerformanceRolloutStageCapture = {
  stage: DebugCompareRolloutStage;
  baseline_deployment_id: string;
  status: 'in_progress' | 'waiting_for_telemetry' | 'pending_capture' | 'captured' | 'telemetry_expired' | 'unavailable';
  /**
   * Earliest capture time for a closed stage.
   */
  ready_at?: string;
  snapshot_id?: string;
  evidence_status?: ReleasePerformanceEvidenceStatus;
};

