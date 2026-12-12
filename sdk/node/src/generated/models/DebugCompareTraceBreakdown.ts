/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DebugCompareTraceCoverage } from './DebugCompareTraceCoverage.js';
import type { DebugCompareTracePattern } from './DebugCompareTracePattern.js';
/**
 * Observed patterns in a recent bounded sample of individually retained slow requests on each release.
 */
export type DebugCompareTraceBreakdown = {
  route: string;
  slow_request_threshold_ms: number;
  /**
   * Max newest individual requests inspected per side.
   */
  sample_limit: number;
  baseline: DebugCompareTraceCoverage;
  target: DebugCompareTraceCoverage;
  patterns: Array<DebugCompareTracePattern>;
};

