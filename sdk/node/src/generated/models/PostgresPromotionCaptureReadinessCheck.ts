/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresPromotionCaptureNextAction } from './PostgresPromotionCaptureNextAction.js';
/**
 * A prerequisite and its observed readiness for PostgreSQL query capture.
 */
export type PostgresPromotionCaptureReadinessCheck = {
  name: 'capture' | 'binding' | 'query_insights' | 'webhook';
  status: 'ready' | 'blocked' | 'waiting_for_samples' | 'not_configured';
  code: string;
  next_action?: PostgresPromotionCaptureNextAction;
};

