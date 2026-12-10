/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { GitHubCIGate } from './GitHubCIGate.js';
/**
 * Customer-owned project-level GitHub deployment behaviour.
 */
export type GitHubDeploymentPolicy = {
  /**
   * Require an exact native response receipt for this app's GitHub preview check.
   */
  native_preview_required?: boolean;
  ci_gate?: GitHubCIGate;
  project_id: string;
  /**
   * Repository-relative directory of this app's workload. An explicit workload directory takes precedence over the project root.
   */
  workload_root_dir?: string;
  /**
   * Repository-relative root used when the project has a root workload.
   */
  root_dir: string;
  /**
   * Exact paths, one-segment globs, or trailing ** directory patterns that do not trigger builds.
   */
  ignored_paths: Array<string>;
  preview_enabled: boolean;
  preview_ttl_hours: number;
  /**
   * Preview pull requests opened by bots such as Dependabot and Renovate. Off by default so they do not use up the preview allowance.
   */
  preview_bot_prs?: boolean;
  /**
   * Preview draft pull requests. When off, a draft gets its preview once it is marked ready for review.
   */
  preview_draft_prs?: boolean;
  /**
   * Controls calls from project previews to production internal
   * services. `deny` rejects the call before discovery or wake-up;
   * `allow_marked` permits it and marks the request as preview-origin
   * traffic. Legacy projects are migrated to `deny`; `allow_marked`
   * requires an explicit policy update.
   *
   */
  preview_service_policy: 'deny' | 'allow_marked';
  /**
   * The single production deploy authority; GitHub App PR previews continue in either mode.
   */
  production_trigger: 'webhook' | 'actions';
  /**
   * Repository-relative Playwright spec configured for app-mode PR previews.
   */
  preview_browser_spec?: string;
  /**
   * The browser check is in setup and preview readiness is independent of its result.
   */
  preview_browser_advisory?: boolean;
  /**
   * Repository-relative GitHub Actions workflow for the browser check.
   */
  preview_browser_workflow?: string;
  /**
   * How pull requests are previewed. `app` gives each previewed
   * workload its own preview app. `branch` makes environment branch
   * `pr-{N}` of production for each pull request and deploys the PR
   * head into it. Choosing `branch` needs the
   * platform to enable branch previews.
   *
   */
  preview_mode?: 'app' | 'branch';
};

