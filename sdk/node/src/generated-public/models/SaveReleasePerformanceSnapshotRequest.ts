/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DebugCompareResponse } from './DebugCompareResponse.js';
/**
 * A release comparison and optional trace comparisons, with their snapshot proofs intact.
 */
export type SaveReleasePerformanceSnapshotRequest = {
  comparison: DebugCompareResponse;
  trace_comparisons?: Array<DebugCompareResponse>;
};

