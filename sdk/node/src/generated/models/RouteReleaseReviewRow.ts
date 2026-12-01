/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RouteReleaseVerdict } from './RouteReleaseVerdict.js';
export type RouteReleaseReviewRow = {
  method: string;
  path: string;
  /**
   * Candidate minus baseline 5xx rate in percentage points when both samples are large enough.
   */
  error_rate_delta_pp?: number;
  /**
   * Candidate minus baseline p95 latency in milliseconds when both samples are large enough.
   */
  p95_delta_ms?: number;
  verdict: RouteReleaseVerdict;
};

