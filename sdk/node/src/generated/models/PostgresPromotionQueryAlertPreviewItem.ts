/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresPromotionQueryIncidentCall } from './PostgresPromotionQueryIncidentCall.js';
/**
 * One promotion's comparison and predicted alert decision.
 */
export type PostgresPromotionQueryAlertPreviewItem = {
  promotion_id: string;
  completed_at: string;
  baseline_verdict: 'eligible' | 'below_threshold' | 'insufficient_evidence';
  proposed_verdict: 'eligible' | 'below_threshold' | 'insufficient_evidence';
  change: 'newly_eligible' | 'no_longer_eligible' | 'unchanged' | 'insufficient_evidence';
  comparison_code?: string;
  follow_up?: PostgresPromotionQueryIncidentCall;
};

