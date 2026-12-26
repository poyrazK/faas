/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DebugRouteLatencyCohortWindow } from './DebugRouteLatencyCohortWindow.js';
/**
 * Warm and cold-start latency measurements in one window.
 */
export type DebugRouteLatencyStartupWindow = {
  warm: DebugRouteLatencyCohortWindow;
  cold_start: DebugRouteLatencyCohortWindow;
};

