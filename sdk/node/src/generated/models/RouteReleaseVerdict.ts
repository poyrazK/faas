/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RouteReleaseVerdictSignal } from './RouteReleaseVerdictSignal.js';
/**
 * Advisory assessment using the current configured route budget and complete observed minutes shared by both releases.
 */
export type RouteReleaseVerdict = {
  status: 'regressed' | 'within_policy' | 'unknown';
  reason: string;
  budget_source?: string;
  budget_revision?: number;
  shared_minutes: number;
  /**
   * Shared settled minutes required before evaluating the budget.
   */
  minimum_shared_minutes?: number;
  /**
   * Reasons the selected window could not be confirmed, including pending ingestion or missing coverage.
   */
  telemetry_gaps?: Array<string>;
  from?: string;
  until?: string;
  baseline_requests?: number;
  candidate_requests?: number;
  signals: Array<RouteReleaseVerdictSignal>;
};

