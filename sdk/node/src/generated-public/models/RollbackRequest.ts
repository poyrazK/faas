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
   * Optional 180-second fallback for sample-starved guarded splits. Requires progressive and guard_regressions when nonzero.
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

