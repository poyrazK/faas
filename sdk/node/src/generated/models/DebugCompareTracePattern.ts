/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DebugCompareTraceOccurrences } from './DebugCompareTraceOccurrences.js';
export type DebugCompareTracePattern = {
  kind: 'postgresql' | 'other_database' | 'outbound_http';
  baseline: DebugCompareTraceOccurrences;
  target: DebugCompareTraceOccurrences;
};

