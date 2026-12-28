/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DebugRouteLatencyCohort } from './DebugRouteLatencyCohort.js';
/**
 * Baseline and current latency grouped by startup type.
 */
export type DebugRouteLatencyStartupBreakdown = {
  warm: DebugRouteLatencyCohort;
  cold_start: DebugRouteLatencyCohort;
};

