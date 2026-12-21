/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Local development handoff for a recorded single-app GitHub PR head. Configuration includes key names only.
 */
export type PreviewReproductionPlan = {
  preview_slug: string;
  parent_app: string;
  repo_full_name: string;
  pr_number: number;
  commit_sha: string;
  /**
   * Workload directory relative to the repository root. A dot means the root itself.
   */
  source_root: string;
  /**
   * The exact deployment if one exists for this head.
   */
  deployment_id?: string;
  /**
   * Whether the service has a declaration report for this head.
   */
  requirements_known: boolean;
  required_keys: Array<string>;
  /**
   * Required keys supplied by declared PostgreSQL bindings.
   */
  postgres_keys: Array<string>;
  /**
   * Run this local dev command from a clean matching checkout.
   */
  command: string;
};

