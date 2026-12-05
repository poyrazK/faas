/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DebugCompareResponse } from './DebugCompareResponse.js';
import type { DebugCompareTraceBreakdown } from './DebugCompareTraceBreakdown.js';
import type { ReleasePerformanceSnapshotSummary } from './ReleasePerformanceSnapshotSummary.js';
/**
 * An immutable performance comparison with its saved evidence and any retention deadlines.
 */
export type ReleasePerformanceSnapshot = (ReleasePerformanceSnapshotSummary & {
  comparison: DebugCompareResponse;
  trace_breakdowns: Array<DebugCompareTraceBreakdown>;
  /**
   * Minimum request count per side for a route in an automatic capture.
   */
  minimum_requests?: number;
  baseline_evidence_expires_at?: string;
  target_evidence_expires_at?: string;
});

