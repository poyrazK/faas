/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleasePerformanceEvidenceStatus } from './ReleasePerformanceEvidenceStatus.js';
import type { ReleasePerformancePromotion } from './ReleasePerformancePromotion.js';
/**
 * Capture progress and saved comparison, when available, for a recorded promotion.
 */
export type ReleasePerformancePromotionCapture = {
  promotion: ReleasePerformancePromotion;
  status: 'baseline_unavailable' | 'promotion_interrupted' | 'waiting_for_telemetry' | 'pending_capture' | 'captured' | 'telemetry_expired' | 'unavailable';
  ready_at?: string;
  snapshot_id?: string;
  evidence_status?: ReleasePerformanceEvidenceStatus;
};

