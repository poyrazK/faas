/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DebugCompareTraceOccurrences } from './DebugCompareTraceOccurrences.js';
/**
 * A slow-request trace pattern and its observed occurrences on each comparison side.
 */
export type DebugCompareTracePattern = {
  kind: 'postgresql' | 'other_database' | 'outbound_http';
  baseline: DebugCompareTraceOccurrences;
  target: DebugCompareTraceOccurrences;
};

