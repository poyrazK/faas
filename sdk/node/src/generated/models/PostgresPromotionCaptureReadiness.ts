/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresPromotionCaptureDeliveryEvidence } from './PostgresPromotionCaptureDeliveryEvidence.js';
import type { PostgresPromotionCaptureReadinessCheck } from './PostgresPromotionCaptureReadinessCheck.js';
import type { PostgresPromotionCaptureSamples } from './PostgresPromotionCaptureSamples.js';
/**
 * Point-in-time readiness for capturing a comparison and using the configured regression webhook, if any.
 */
export type PostgresPromotionCaptureReadiness = {
  status: 'ready' | 'blocked' | 'waiting_for_samples';
  checked_at: string;
  checks: Array<PostgresPromotionCaptureReadinessCheck>;
  samples?: PostgresPromotionCaptureSamples;
  delivery_evidence?: PostgresPromotionCaptureDeliveryEvidence;
  /**
   * Suggested next check based on recent collection cadence.
   */
  retry_at?: string;
};

