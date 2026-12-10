/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DebugCompareWindow } from './DebugCompareWindow.js';
/**
 * Two effective UTC windows for the selected release pair.
 */
export type DebugCompareBeforeAfter = {
  source: 'recorded_handoff' | 'recorded_promotion' | 'manual';
  /**
   * Recorded full traffic handoff or promotion for automatic windows.
   */
  cutover_at?: string;
  baseline_window: DebugCompareWindow;
  target_window: DebugCompareWindow;
};

