/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DebugCompareRolloutStage } from './DebugCompareRolloutStage.js';
import type { DebugCompareWindow } from './DebugCompareWindow.js';
/**
 * Stage selection, effective comparison window, and coverage requirements for a canary comparison.
 */
export type DebugCompareRolloutStageResult = {
  status: 'available' | 'history_unavailable' | 'stage_unavailable' | 'settling' | 'no_complete_minutes' | 'outside_retention' | 'insufficient_samples';
  /**
   * Recorded stages in newest-first order, returned for list requests.
   */
  stages?: Array<DebugCompareRolloutStage>;
  stage?: DebugCompareRolloutStage;
  window?: DebugCompareWindow;
  /**
   * Minimum requests per release on a route for a qualified p95 change.
   */
  minimum_requests?: number;
};

