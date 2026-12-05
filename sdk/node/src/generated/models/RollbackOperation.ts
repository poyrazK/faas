/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { BindingCheckFinding } from './BindingCheckFinding.js';
import type { RollbackCacheStatus } from './RollbackCacheStatus.js';
/**
 * Durable progress of a rollback. A checked historical rollback reports its binding gates; a plain rollback (manual, dashboard, alert, or first-wake 5xx auto-rollback) reports preparing until its target serves (complete, with recovery_ms) or fails. This receipt grants no authority to reuse binding evidence or move traffic for another operation.
 */
export type RollbackOperation = {
  id: string;
  app_id: string;
  scope: string;
  target_deployment_id: string;
  current_deployment_id: string;
  status: 'preparing' | 'ready' | 'blocked' | 'routing' | 'complete' | 'failed';
  service: boolean;
  reason?: string;
  code?: string;
  blockers?: Array<BindingCheckFinding>;
  created_at: string;
  updated_at: string;
  /**
   * Project operation holding this exact rollback for coordinated cutover.
   */
  project_rollback_id?: string;
  completed_at?: string | null;
  audit_id?: string;
  /**
   * What started a plain rollback or an automatic event-loss checked rollback.
   */
  trigger?: 'manual' | 'auto_5xx' | 'alert' | 'post_release' | 'event_loss_watch' | 'event_execution_watch';
  /**
   * Milliseconds from the plain rollback request until its target served. Present once a plain rollback is complete.
   */
  recovery_ms?: number;
  /**
   * Why a failed plain rollback did not restore the previous release; code carries the stable error code.
   */
  error?: string;
  cache?: RollbackCacheStatus;
};

