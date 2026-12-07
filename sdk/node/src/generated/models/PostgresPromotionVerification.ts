/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresPromotionQueryAlertThresholds } from './PostgresPromotionQueryAlertThresholds.js';
import type { PostgresPromotionQueryIncidentCall } from './PostgresPromotionQueryIncidentCall.js';
import type { PostgresPromotionVerificationExplanation } from './PostgresPromotionVerificationExplanation.js';
/**
 * The PostgreSQL evidence and readiness verdict for verifying a specific promoted release.
 */
export type PostgresPromotionVerification = {
  promotion_id: string;
  project_id: string;
  project: string;
  environment_id: string;
  environment: string;
  from_environment: string;
  previous_release_id?: string;
  target_release_id?: string;
  database_id?: string;
  status: 'passed' | 'regressed' | 'pending' | 'inconclusive';
  code: string;
  thresholds: PostgresPromotionQueryAlertThresholds;
  checked_at: string;
  retry_at?: string;
  captured_at?: string;
  expires_at?: string;
  follow_up?: PostgresPromotionQueryIncidentCall;
  explanation?: PostgresPromotionVerificationExplanation;
};

