/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { BindingCheckFinding } from './BindingCheckFinding.js';
import type { DatabaseSwitchVerification } from './DatabaseSwitchVerification.js';
import type { PromotionServingVerification } from './PromotionServingVerification.js';
import type { RollbackCacheStatus } from './RollbackCacheStatus.js';
import type { RollbackLiveTraffic } from './RollbackLiveTraffic.js';
import type { RollbackPreCutoverHealth } from './RollbackPreCutoverHealth.js';
import type { RollbackRouting } from './RollbackRouting.js';
import type { RollbackStage } from './RollbackStage.js';
/**
 * Durable progress of a rollback. A checked historical rollback reports its binding gates; a plain rollback (manual, dashboard, alert, or first-wake 5xx auto-rollback) reports preparing until its target serves (complete, with recovery_ms) or fails. This receipt grants no authority to reuse binding evidence or move traffic for another operation.
 */
export type RollbackOperation = {
  /**
   * The target receives 10%, 50% and then 100% of traffic, subject to health and route budgets.
   */
  progressive?: boolean;
  /**
   * Both partial splits require healthy comparisons against the predecessor.
   */
  guard_regressions?: boolean;
  /**
   * Optional 180-second fallback for sample-starved guarded splits. Requires progressive and guard_regressions when nonzero.
   */
  traffic_window_seconds?: number;
  routing?: RollbackRouting;
  restoration?: RollbackRouting;
  /**
   * Partial traffic splits in order. The operation stays ready until full cutover.
   */
  stages?: Array<RollbackStage>;
  live_traffic?: RollbackLiveTraffic;
  /**
   * With live traffic verification, permit one protected undo after confirming a sustained 5xx breach on the same route again.
   */
  undo_on_live_traffic_failure?: boolean;
  /**
   * Opt a guarded progressive rollback into one protected undo after a newer settled window confirms the same p95 breach and the predecessor met that route budget in both accepted 50% windows.
   */
  undo_on_latency_failure?: boolean;
  /**
   * With verify, allow one protected undo after the first production verification fails with a confirmed 5xx from the target revision. Disabled by default.
   */
  undo_on_health_failure?: boolean;
  /**
   * A pending decision can become started, blocked or skipped. If started, follow undo_operation_id for the separate undo result.
   */
  auto_undo_status?: string;
  /**
   * Reason automatic undo is pending, skipped or blocked.
   */
  auto_undo_code?: string;
  /**
   * Earliest time of the next p95 confirmation check while automatic undo is pending.
   */
  auto_undo_next_check_at?: string;
  /**
   * Fixed deadline for p95 confirmation and the protected automatic undo cutover.
   */
  auto_undo_deadline?: string;
  /**
   * Routing deadline, including partial stages for progressive rollbacks. Expiry yields status failed and code rollback_cutover_expired.
   */
  cutover_deadline?: string;
  /**
   * When cancellation or deadline expiry stopped this operation before cutover.
   */
  stopped_at?: string;
  /**
   * Account that cancelled this rollback.
   */
  cancelled_by?: string;
  undo_of?: string;
  undo_operation_id?: string;
  undo_until?: string;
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
   * Failed promotion that supplied the original production GET.
   */
  promotion_attempt_id?: string;
  /**
   * Comparison repair whose failed production GET is being verified on the restored predecessor.
   */
  comparison_id?: string;
  /**
   * The target was selected from a confirmed production regression boundary.
   */
  restore_last_passing?: boolean;
  pre_cutover_health?: RollbackPreCutoverHealth;
  verification?: DatabaseSwitchVerification;
  /**
   * Production GET paths captured at admission. Routing can be complete while verification is still checking.
   */
  verification_paths?: Array<string>;
  /**
   * App-relative GET checked against the restored release.
   */
  verification_path?: string;
  serving_verification?: PromotionServingVerification;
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

