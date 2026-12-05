/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DebugCompareInterval } from './DebugCompareInterval.js';
/**
 * Exact effective windows from an earlier comparison. Replaces since and until.
 */
export type DebugCompareSavedWindows = {
  baseline: DebugCompareInterval;
  /**
   * Required for before/after comparisons. Shared and rollout comparisons use the baseline interval for both sides.
   */
  target?: DebugCompareInterval;
};

