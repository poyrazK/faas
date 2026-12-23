/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DatabaseSwitchHealthPolicy } from './DatabaseSwitchHealthPolicy.js';
/**
 * Body for POST /v1/apps/{slug}/rollback. All fields optional. Without a body the handler falls back to rolling back to the most-recent superseded deployment (pre-#976 behaviour). With `target_deployment_id` set, the handler validates that the named deployment belongs to this app and is superseded or live with zero traffic.
 */
export type RollbackRequest = {
  /**
   * For an exact checked request-mode code rollback, shift traffic through 10%, 50% and 100%. Enables prepared and production probes, 5xx and p95 verification. Requires both route budgets. A partial failure withdraws the split if still owned. Post-cutover undo requires separate consent.
   */
  progressive?: boolean;
  /**
   * Require healthy comparisons against the predecessor during both partial splits. Requires progressive. A sustained relative 5xx or p95 regression or a stage that times out withdraws the split.
   */
  guard_regressions?: boolean;
  /**
   * Use a 180-second window when a guarded traffic split has too few samples. A nonzero value requires progressive and guard_regressions.
   */
  traffic_window_seconds?: number;
  /**
   * With verify, require two settled windows within configured production route budgets after gateway acknowledgement. By default only 5xx budgets apply.
   */
  verify_live_traffic?: boolean;
  /**
   * With verify and verify_live_traffic, also check configured p95 budgets. Requires at least one latency budget and 100 eligible requests per window.
   */
  verify_latency?: boolean;
  /**
   * Authorize one protected undo if live traffic verification reconfirms a sustained 5xx breach on the same route.
   */
  undo_on_live_traffic_failure?: boolean;
  /**
   * Allow one protected undo when a later settled window reconfirms the guarded rollback's p95 breach and the predecessor was within budget in both accepted 50% windows.
   */
  undo_on_latency_failure?: boolean;
  /**
   * Permit one protected undo if the initial production health check attributes a confirmed 5xx to the target revision. Requires verify and defaults to false.
   */
  undo_on_health_failure?: boolean;
  /**
   * Server-side time limit in seconds from admission to routing for a checked code rollback. Includes partial stages through 100% for progressive routing. Omit to leave the cutover period unlimited.
   */
  cutover_within_seconds?: number;
  /**
   * Require attributed 2xx responses from the prepared revision at zero traffic before switching. Requires verify.
   */
  verify_before_cutover?: boolean;
  /**
   * Verify the exact checked code rollback after routing using the recorded public HTTP paths. Requires a target and expected current deployment. Incompatible with database restore or a promotion selector.
   */
  verify?: boolean;
  /**
   * Require the exact current and target UUIDs to still match the most recent verified production rollback pair. Cannot acknowledge release commands or restore databases.
   */
  last_healthy?: boolean;
  /**
   * The UUID or vN of the deployment to promote back to 'live'. Must belong to the same app as the URL slug, and be superseded or live with zero traffic. Nil/empty falls back to the most-recent superseded deployment (legacy behaviour).
   */
  target_deployment_id?: string;
  /**
   * When set, the handler stamps the deployment_audit row's alert_rule_id column with this UUID so an operator can cross-link the audit timeline back to /dashboard/alerts/{id}. Wire-additive; the field is ignored when nil/empty. Only privileged in-process callers (the metering service ActionDispatcher) set this; the API does not enforce role because the endpoint already requires MFA + ScopesDeployWrite.
   */
  alert_rule_id?: string;
  /**
   * Exact current deployment UUID or vN. Together with an explicit target starts the checked asynchronous workflow and returns rollback_operation. Rejects a changed current deployment instead of selecting another one.
   */
  expected_current_deployment_id?: string;
  /**
   * Retained failed promotion for the exact checked rollback pair. Requires Rollback-Attempt-ID and uses the failure's GET for verification after cutover.
   */
  promotion_attempt_id?: string;
  /**
   * With promotion_attempt_id, restore the exact predecessor of the comparison repair after an attributed production GET failure. Requires the comparison's stable Rollback-Attempt-ID.
   */
  comparison_id?: string;
  /**
   * With promotion_attempt_id, require retained production checks to confirm the explicit target as the last passing release for the same GET.
   */
  restore_last_passing?: boolean;
  /**
   * One-line reason for an exact checked rollback. Cannot be combined with alert_rule_id.
   */
  reason?: string;
  /**
   * Confirm the release commands. A code-only rollback leaves their database changes in place.
   */
  acknowledge_releases?: boolean;
  /**
   * Also restore the managed PostgreSQL database the crossed release commands migrated to just before the earliest of them, and switch the app to that copy. Requires acknowledge_releases and the postgres:manage scope; cannot be combined with expected_current_deployment_id. The response carries database_switch; the code rollback happens inside it while the app is fenced.
   */
  restore_databases?: boolean;
  health_policy?: DatabaseSwitchHealthPolicy;
  /**
   * Require the reviewed restore plan with restore_databases and acknowledge_releases. A change returns 409.
   */
  restore_plan_hash?: string;
};

