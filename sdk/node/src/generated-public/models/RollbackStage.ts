/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RollbackLiveTraffic } from './RollbackLiveTraffic.js';
import type { RollbackRegressionGuard } from './RollbackRegressionGuard.js';
import type { RollbackRouting } from './RollbackRouting.js';
import type { RollbackStageComparison } from './RollbackStageComparison.js';
/**
 * One partial traffic split in a progressive rollback. The 100% result is recorded on the operation.
 */
export type RollbackStage = {
  /**
   * Percentage assigned to the target during this stage, either 10 or 50.
   */
  traffic_percent: number;
  started_at: string;
  healthy_since?: string;
  last_healthy_at?: string;
  /**
   * Consecutive healthy probe rounds on the exact target at this split.
   */
  successes: number;
  traffic: RollbackLiveTraffic;
  routing?: RollbackRouting;
  comparison?: RollbackStageComparison;
  regression_guard?: RollbackRegressionGuard;
  /**
   * When the gateways confirmed that the predecessor returned to 100%.
   */
  restored_at?: string;
};

