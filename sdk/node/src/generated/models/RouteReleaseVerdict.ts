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
  from?: string;
  until?: string;
  baseline_requests?: number;
  candidate_requests?: number;
  signals: Array<RouteReleaseVerdictSignal>;
};

