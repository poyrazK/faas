/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { CanaryPresetSpec } from './CanaryPresetSpec.js';
import type { DeploymentHealthcheck } from './DeploymentHealthcheck.js';
/**
 * Body for the informational `sidecar` form field on POST /v1/apps/{slug}/deployments/source-tarball. The CLI is the trust root for this deploy path; the API does NOT consult `github_installations` and does NOT attempt a server-side git fetch. The sidecar fields are recorded on the build row for provenance only — the build pipeline does NOT use them to fetch upstream.
 */
export type SourceTarballDeployRequest = {
  /**
   * Startup readiness for this source-tarball deployment. Select exactly one HTTP path or standard gRPC health probe; omitted preserves source inference.
   */
  healthcheck?: DeploymentHealthcheck;
  /**
   * `owner/repo` from the customer's git remote, parsed by the CLI. nil when the sidecar is omitted entirely.
   */
  repo?: string | null;
  /**
   * 40-char lowercase SHA from `git rev-parse HEAD`. Informational only; the build pipeline does NOT pin to this SHA.
   */
  ref?: string | null;
  /**
   * Skip reconciling trigger declarations from the uploaded gregale manifest; app defaults and event subscriptions remain unchanged by this flag.
   */
  no_triggers?: boolean;
  /**
   * Registered project environment to target for this local tarball deployment.
   */
  environment?: string;
  /**
   * Free-form operator note on the tarball deploy request (≤280 chars). Example: 'Emergency rollback after payment provider incident'.
   */
  reason?: string;
  /**
   * Closed-set annotation tag on the tarball deploy request for grouping/filtering.
   */
  tag?: 'incident_recovery' | 'hotfix' | 'scheduled_maintenance' | 'compliance_hold' | 'partner_request';
  /**
   * Human-readable actor label on the tarball deploy request. CLI auto-captures from `git config user.name`; the GitHub integration stamps pusher.name; the GitHub Action defaults to ${{ github.actor }}.
   */
  deployed_by?: string;
  /**
   * Pull-request number that drove this tarball deploy request (the GitHub integration pull_request.number; Action ${{ github.event.pull_request.number }}). NULL for push-to-main with no inferred PR.
   */
  pr_number?: number;
  /**
   * Explicit initial traffic weight for this source-tarball deployment. Omitted uses the normal stable rollout; zero stages a dark live revision.
   */
  traffic_percent?: number | null;
  /**
   * Canary rollout policy for this source-tarball deployment. Mutually exclusive with traffic_percent.
   */
  canary?: (CanaryPresetSpec | null);
  /**
   * Source-tarball deployment opt-in for first-wake 5xx auto-rollback; Pro/Scale only, with omitted or null defaulting to false.
   */
  rollback_on_5xx?: boolean | null;
  /**
   * One-use operator override to allow this deployment to cut over while queued MCP tasks still need handler versions it does not provide.
   */
  mcp_task_migration_override?: boolean;
  /**
   * Preview. Deploy although the app's migration_check is block and the source brings risky SQL migrations.
   */
  accept_migration_risks?: boolean;
  /**
   * Preview. Deploy although the app's api_change_check is block and the source brings API changes that break clients.
   */
  accept_api_changes?: boolean;
  /**
   * Release this source tarball to production while a deploy freeze is active; the reason is audited.
   */
  override_freeze?: string;
  /**
   * Build this source tarball now, keep it live without traffic, and start its production rollout at this time; deploy freezes are checked at that time.
   */
  release_at?: string;
  /**
   * Slack or email notification channels told when this source tarball, scheduled with release_at, starts or cannot start.
   */
  release_notify?: Array<string>;
  /**
   * Opt this source-tarball deployment out of temporary startup CPU headroom. Omitted or null preserves the default boost.
   */
  disable_startup_cpu_boost?: boolean | null;
};

