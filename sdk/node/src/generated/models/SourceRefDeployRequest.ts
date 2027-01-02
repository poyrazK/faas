/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { CanaryPresetSpec } from './CanaryPresetSpec.js';
import type { DeploymentHealthcheck } from './DeploymentHealthcheck.js';
import type { SourceReviewResponse } from './SourceReviewResponse.js';
/**
 * JSON body for POST /v1/apps/{slug}/deployments/source-ref. The headless CI deploy
 * path: `repo` resolves to an install-token-bound fetch, `ref` is
 * the customer's chosen input (branch / tag / SHA — server
 * resolves to a 40-char SHA before stamping the deployment row).
 *
 */
export type SourceRefDeployRequest = {
  /**
   * Reviewed native service handoff or worker generation activation. Requires expected_source, omitted traffic, an unprotected target and matching workload mode.
   */
  native_rollout?: 'service' | 'worker';
  /**
   * Commit-pinned staging or native rollout guard. Requires no_triggers, an exact commit, and no rollout overrides. Repository declarations are not imported. Named targets freeze reviewed settings; the response includes staged_review.
   */
  expected_source?: SourceReviewResponse;
  /**
   * Startup readiness for this source-ref deployment. Select exactly one HTTP path or standard gRPC health probe; omitted preserves source inference.
   */
  healthcheck?: DeploymentHealthcheck;
  /**
   * GitHub owner/name slug, e.g. `onebox-faas/hello`.
   */
  repo: string;
  /**
   * Commit ref — 40-char SHA, branch, or tag. api.github.com
   * /repos/<repo>/commits/<ref> resolves branch / tag inputs
   * to a pinned SHA before the tarball fetch starts. The wire
   * shape pins to the resolved 40-char SHA (server override;
   * caller's `ref` is preserved on the `deploy.source_ref`
   * audit row for traceability).
   *
   */
  ref: string;
  /**
   * Optional branch provenance for a request whose `ref` is a full
   * commit SHA. The server verifies this branch still points at the
   * fetched commit, then rechecks it immediately before promotion.
   * GitHub Actions push deployments use this to keep their immutable
   * event SHA from becoming stale during a long build. Omit for an
   * explicit pinned deployment or a tag.
   *
   */
  source_branch?: string;
  /**
   * App-relative GET path that must return HTTP 2xx from the exact candidate before it is ready. Requires reviewed zero-traffic staging of the bound production branch.
   */
  stage_verification_path?: string;
  /**
   * Exact GitHub Actions workflow path and job display name in .github/workflows/FILE.yml:JOB format. Requires stage_verification_path.
   */
  stage_github_check?: string;
  /**
   * GitHub Actions workflow and job in .github/workflows/FILE.yml:JOB format. Binds the job's run and temporary access to the staged deployment. Requires stage_verification_path and is mutually exclusive with stage_github_check.
   */
  stage_deployment_check?: string;
  /**
   * Repository-relative Playwright spec that must pass on the exact candidate before it takes traffic. Requires stage_verification_path.
   */
  stage_browser_check_spec?: string;
  /**
   * Opt in to a GitHub deployment status after this release passes exact production verification. Requires stage_verification_path.
   */
  stage_verification_workflow?: boolean;
  /**
   * Forward-compat field. only supports `tarball`.
   */
  format?: 'tarball';
  /**
   * Registered project environment to target for this source-ref deployment.
   */
  environment?: string;
  /**
   * Skip applying trigger declarations from the fetched gregale.yaml; workflow definitions are still deployed.
   */
  no_triggers?: boolean;
  /**
   * Free-form operator note (≤280 chars). Example: 'Emergency rollback after payment provider incident'.
   */
  reason?: string;
  /**
   * Closed-set annotation tag for grouping/filtering.
   */
  tag?: 'incident_recovery' | 'hotfix' | 'scheduled_maintenance' | 'compliance_hold' | 'partner_request';
  /**
   * Human-readable actor label. CLI auto-captures from `git config user.name`; the GitHub integration stamps pusher.name; the GitHub Action defaults to ${{ github.actor }}.
   */
  deployed_by?: string;
  /**
   * Pull-request number when the wire offers it (the GitHub integration pull_request.number; Action ${{ github.event.pull_request.number }}). NULL for push-to-main with no inferred PR.
   */
  pr_number?: number;
  /**
   * Explicit initial traffic weight for this source-ref deployment. Omitted uses the normal stable rollout; zero stages a dark live revision.
   */
  traffic_percent?: number | null;
  /**
   * Canary rollout policy for this source-ref deployment. Mutually exclusive with traffic_percent.
   */
  canary?: (CanaryPresetSpec | null);
  /**
   * Source-ref deployment opt-in for first-wake 5xx auto-rollback; Pro/Scale only, with omitted or null defaulting to false.
   */
  rollback_on_5xx?: boolean | null;
  /**
   * Source-ref deployment grant consumed once to permit cutover despite outstanding tasks requiring omitted handler versions.
   */
  mcp_task_migration_override?: boolean;
  /**
   * Preview. Accept the risky SQL migrations of this ref when the app's migration_check is block.
   */
  accept_migration_risks?: boolean;
  /**
   * Preview. Accept this ref's API changes that break clients when the app's api_change_check is block.
   */
  accept_api_changes?: boolean;
  /**
   * Release this source ref to production while a deploy freeze is active; the reason is audited.
   */
  override_freeze?: string;
  /**
   * Build this source ref now, keep it live without traffic, and start its production rollout at this time; deploy freezes are checked at that time.
   */
  release_at?: string;
  /**
   * Slack or email notification channels told when this source ref, scheduled with release_at, starts or cannot start.
   */
  release_notify?: Array<string>;
  /**
   * Opt this source-ref deployment out of temporary startup CPU headroom. Omitted or null preserves the default boost.
   */
  disable_startup_cpu_boost?: boolean | null;
};

