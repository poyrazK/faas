/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AgentApprovalPendingInfo } from './AgentApprovalPendingInfo.js';
import type { BindingCheckReport } from './BindingCheckReport.js';
import type { EnvironmentChange } from './EnvironmentChange.js';
import type { EventLossPromotionReport } from './EventLossPromotionReport.js';
import type { FieldError } from './FieldError.js';
import type { FirstGitWorkloadCandidate } from './FirstGitWorkloadCandidate.js';
import type { LogExcerpt } from './LogExcerpt.js';
import type { MCPToolScanFinding } from './MCPToolScanFinding.js';
import type { PlanUpgrade } from './PlanUpgrade.js';
import type { ProjectPromotionBackupGate } from './ProjectPromotionBackupGate.js';
import type { ProjectPromotionPostgresSchemaObservation } from './ProjectPromotionPostgresSchemaObservation.js';
import type { ReleaseApprovalStatus } from './ReleaseApprovalStatus.js';
import type { ReleaseFreeze } from './ReleaseFreeze.js';
import type { ReleaseRestorePoint } from './ReleaseRestorePoint.js';
import type { RollbackCrossedRelease } from './RollbackCrossedRelease.js';
import type { RunBudgetRefusal } from './RunBudgetRefusal.js';
import type { SandboxJobRevisionSummary } from './SandboxJobRevisionSummary.js';
import type { SandboxSyncConflict } from './SandboxSyncConflict.js';
import type { SecretFinding } from './SecretFinding.js';
import type { SourceConfigurationPreflight } from './SourceConfigurationPreflight.js';
/**
 * RFC 9457 problem+json envelope. The `code` field is the stable
 * machine-readable identifier; clients branch on it. `limit` and
 * `observed` are populated on quota errors. `docs_url` points the
 * user at the next action. Common customer-facing codes and recovery
 * guidance are listed in `docs/errors.md`. `billing_portal_url` is
 * populated on `code: payment_required` when the customer already has a
 * provider subscription and must update it in the provider
 * portal. `checkout_url` is populated when a new hosted checkout
 * is required. `paddle_checkout_url` is retained as a legacy
 * alias for Paddle clients, and `tx_id` carries the provider
 * checkout handle when one exists.
 *
 * `errors` carries per-field detail (Cloudflare / Stripe shape)
 * for 422 sites that emit a list of field-level failures — used
 * today by the kind=validate edge rule so a JSON Schema
 * rejection renders as a form-field list the dashboard can
 * iterate without parsing prose. Optional + omitempty so every
 * other problem+json site keeps its existing flat shape unchanged.
 *
 */
export type Problem = {
  configuration_preflight?: SourceConfigurationPreflight;
  promotion_backup_gate?: ProjectPromotionBackupGate;
  /**
   * Evidence for a sandbox_job_promotion_blocked conflict. The active revision remains unchanged.
   */
  sandbox_job_definition_gate?: {
    current: SandboxJobRevisionSummary;
    baseline: SandboxJobRevisionSummary;
    mode: 'fail';
    comparison_mode: 'strict' | 'matched';
    /**
     * In matched mode the baseline summary includes only paired jobs. Any unmatched current job prevents evaluation.
     */
    matching?: {
      pairs: Array<{
        current_job_id: string;
        baseline_job_id: string;
      }>;
      unmatched_current?: Array<string>;
      excluded_baseline?: Array<string>;
      cancelled_current?: Array<string>;
      cancelled_baseline?: Array<string>;
    };
    min_runs: number;
    window: number;
    comparable_pairs: number;
    outcome: 'failed' | 'not_evaluated';
    reason: string;
    checks: Array<{
      metric: string;
      unit: 'percent' | 'percentage_points';
      limit: number;
      observed?: number;
      outcome: 'passed' | 'exceeded' | 'not_evaluated';
      reason: string;
    }>;
  };
  promotion_schema_check?: ProjectPromotionPostgresSchemaObservation;
  /**
   * Retained-event evidence for a rejected guarded promotion.
   */
  event_loss_promotion?: EventLossPromotionReport;
  /**
   * The running project rollback identified by a project rollback start conflict.
   */
  active_operation_id?: string;
  /**
   * Deployable roots found by a first Git deploy plan that needs a source_root. Re-plan with one.
   */
  workload_candidates?: Array<FirstGitWorkloadCandidate>;
  /**
   * A first Git deploy plan found the framework but no start command it can trust. Re-plan with start_command.
   */
  start_command_required?: boolean;
  /**
   * The best guess at the start command when start_command_required is set. Confirm it or choose another.
   */
  suggested_start_command?: string;
  run_budget?: RunBudgetRefusal;
  /**
   * Observed channel head on realtime_sequence_conflict.
   */
  current_sequence?: number;
  agent_approval?: AgentApprovalPendingInfo;
  condition_field?: string;
  condition_index?: number;
  field_exists?: boolean;
  entity_key?: string;
  expected_version?: number;
  current_version?: number;
  entity_exists?: boolean;
  message_index?: number;
  /**
   * Requested channel head precondition.
   */
  expected_sequence?: number;
  bindings_check?: BindingCheckReport;
  /**
   * Release commands crossed by a code rollback or undone by a database restore.
   */
  crossed_releases?: Array<RollbackCrossedRelease>;
  /**
   * rollback_crosses_release: how to restore each managed PostgreSQL database to before those releases.
   */
  restore_points?: Array<ReleaseRestorePoint>;
  /**
   * sandbox_sync_conflict: each path a workspace sync refused; nothing was changed.
   */
  sync_conflicts?: Array<SandboxSyncConflict>;
  /**
   * Review hash for a database restore awaiting confirmation.
   */
  restore_plan_hash?: string;
  /**
   * release_frozen: the freezes refusing the release.
   */
  freezes?: Array<ReleaseFreeze>;
  release_approval?: ReleaseApprovalStatus;
  environment_change?: EnvironmentChange;
  /**
   * With environment_change_approval_required, the path to poll for the held change's state; repeat the request once it is approved.
   */
  environment_change_path?: string;
  type?: string;
  title: string;
  status: number;
  /**
   * URI reference identifying this problem occurrence when supplied by the caller.
   */
  instance?: string;
  /**
   * Stable machine-readable error code. See StatusForCode.
   */
  code: string;
  detail?: string;
  limit?: number | null;
  observed?: number | null;
  /**
   * Machine-readable quota identifier for the limit and observed fields.
   */
  limit_kind?: string;
  /**
   * Explicit byte limit for request-body and other byte-oriented errors.
   */
  limit_bytes?: number | null;
  /**
   * Observed byte count for request-body and other byte-oriented errors.
   */
  observed_bytes?: number | null;
  docs_url?: string;
  /**
   * Retry delay promoted from the HTTP Retry-After header by SDK clients when the header uses delta-seconds.
   */
  retry_after_seconds?: number;
  /**
   * Provider-neutral hosted checkout URL on a `payment_required`
   * 402 when a paid plan upgrade requires a new subscription.
   *
   */
  checkout_url?: string;
  /**
   * On a `consumer_plan_limit_exceeded` 429, the API's hosted page
   * where the consumer moves to another plan. On a platform tenant's
   * request budget or missing feature refusal, the tenant's plan page.
   *
   */
  upgrade_url?: string;
  plan_upgrade?: PlanUpgrade;
  /**
   * On a `tenant_feature_not_included` 403, the key of the plan
   * feature the platform tenant lacks.
   *
   */
  feature?: string;
  billing_portal_url?: string;
  /**
   * Legacy Paddle-hosted checkout URL on a `payment_required`
   * 402. Prefer the provider-neutral `checkout_url` field.
   *
   */
  paddle_checkout_url?: string;
  /**
   * Paddle transaction handle (`txn_…`) on a `payment_required`
   * 402. Empty on the Stripe path. The dashboard renders this as
   * a confirmation id after the customer completes checkout.
   *
   */
  tx_id?: string;
  /**
   * Per-field validation detail. Populated by 422 sites that
   * emit a list of field-level failures. Each entry is a
   * `FieldError` (Cloudflare / Stripe shape: field + expected
   * + got) so an SDK can drive form-field UI without parsing
   * prose.
   *
   */
  errors?: Array<FieldError>;
  /**
   * Per-line secret-scan detail. Populated by 422 sites with
   * `code: secret_scan_strict` (the server-side scan rejection,
   * and the CLI's `--secret-scan=strict` client-side rejection). The shape
   * is shared with the on-disk `SecretScanResult` so a
   * programmatic consumer can render the same UI for both
   * rejection paths. Optional + omitempty.
   *
   */
  secret_findings?: Array<SecretFinding>;
  /**
   * High-severity tool safety scan findings. Populated by 422
   * `code: mcp_tool_scan_blocked`.
   *
   */
  tool_scan_findings?: Array<MCPToolScanFinding>;
  /**
   * Customer-facing remediation nudge attached to a
   * `code: secret_scan_strict` 422 envelope (e.g. "move
   * detected secrets to `gregale secrets set`"). Mirrors
   * the `FieldError` shape's prose pattern so the dashboard
   * / SDK can render the hint as a one-line footer without
   * parsing prose. Optional + omitempty.
   *
   */
  secret_hint?: string;
  /**
   * Single short next-action line lifted from the
   * error-explanation catalog. Populated by the 9 cluster-
   * owned RFC 7807 codes (app_not_listening,
   * app_loopback_bound, app_arch_mismatch,
   * env_var_missing, app_healthz_unauthorized,
   * app_runtime_oom, dep_install_failed,
   * app_startup_timeout, stateless_only_violation). The
   * CLI renders this as the first line of the 5-line
   * error shape (`hint: <hint>`). Optional + omitempty
   * so every other problem+json site keeps its existing
   * 3-line shape unchanged.
   *
   */
  hint?: string;
  /**
   * Human-readable cause with the observed value templated
   * in (error-explanations cluster).
   * Distinct from `detail`: `detail` is the platform's
   * machine-stable message; `why` is the customer-facing
   * explanation. Multi-line (≤512 bytes per catalog row). Optional + omitempty.
   *
   */
  why?: string;
  /**
   * Prescriptive remediation (1-3 lines, error-explanations
   * cluster). Distinct from `hint`:
   * `hint` is a single line, `fix` is the bulleted
   * remediation list. The CLI renders this as
   * `→ fix: <fix>` with literal newlines preserved so the
   * multi-line shape survives. Optional + omitempty.
   *
   */
  fix?: string;
  /**
   * Per-line log excerpts that explain the failure (error-
   * explanations cluster). The
   * detection site attaches the last N log lines that
   * caused the failure (capped at 20 entries × 512 bytes
   * each per CLI tripwire). The CLI renders the first 5
   * inline as a fenced block. Optional + omitempty.
   *
   */
  relevant_logs?: Array<LogExcerpt>;
  /**
   * The runnable commands quoted in `fix`, in order, with this
   * failure's values (app, deployment) filled in. A command that
   * still needs a value nobody knew is left out rather than shown
   * with a placeholder. Omitted when there are none.
   *
   */
  fix_commands?: Array<string>;
  /**
   * Whether repeating the same request can succeed without a
   * change: true for rate limits, a Retry-After and transient
   * platform errors; false when the request or the app must
   * change. Absent when unknown.
   *
   */
  retryable?: boolean;
  /**
   * The hosted page where the consumer saves the missing upstream
   * credential. Set on 428 `consumer_credential_required` when the
   * gateway could link one.
   *
   */
  setup_url?: string;
  /**
   * The credential field the request is missing. Set on 428
   * `consumer_credential_required`.
   *
   */
  credential?: string;
};

