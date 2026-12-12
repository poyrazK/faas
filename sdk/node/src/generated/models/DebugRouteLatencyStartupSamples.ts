/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DebugRouteLatencySample } from './DebugRouteLatencySample.js';
/**
 * Individual retained requests at or above their startup group's p95 in the observed window. An empty object means no eligible individual requests were retained.
 */
export type DebugRouteLatencyStartupSamples = {
  warm?: DebugRouteLatencySample;
  cold_start?: DebugRouteLatencySample;
};

