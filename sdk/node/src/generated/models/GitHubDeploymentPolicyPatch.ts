/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { GitHubCIGate } from './GitHubCIGate.js';
import type { PreviewBrowserRequirement } from './PreviewBrowserRequirement.js';
/**
 * Partial replacement for a project's GitHub deployment policy.
 */
export type GitHubDeploymentPolicyPatch = {
  /**
   * Require an exact native response receipt for this app's GitHub preview check.
   */
  native_preview_required?: boolean;
  ci_gate?: GitHubCIGate;
  root_dir?: string;
  ignored_paths?: Array<string>;
  preview_enabled?: boolean;
  preview_ttl_hours?: number;
  preview_bot_prs?: boolean;
  preview_draft_prs?: boolean;
  preview_service_policy?: 'deny' | 'allow_marked';
  production_trigger?: 'webhook' | 'actions';
  /**
   * New or changed Playwright spec to prepare in advisory mode. An empty value clears the check.
   */
  preview_browser_spec?: string;
  /**
   * YAML workflow path directly under .github/workflows. Defaults to .github/workflows/gregale.yml for a new check.
   */
  preview_browser_workflow?: string;
  require_preview_browser?: PreviewBrowserRequirement;
  preview_mode?: 'app' | 'branch';
};

