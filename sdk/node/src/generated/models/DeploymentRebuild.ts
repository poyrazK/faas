/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A reviewed or accepted rebuild with its original source and staged deployment.
 */
export type DeploymentRebuild = {
  /**
   * Reuse this receipt ID after an interrupted apply.
   */
  id: string;
  original_deployment_id: string;
  app: string;
  repository: string;
  commit_sha: string;
  /**
   * Empty for repository root.
   */
  source_root: string;
  cache_mode: 'reuse' | 'bypass';
  status: 'planned' | 'submitting' | 'resume_available' | 'accepted' | 'expired';
  /**
   * Time by which a new submission must start.
   */
  expires_at: string;
  /**
   * HTTP GET path used for exact-release staging.
   */
  probe_path: string;
  predecessor_deployment_id: string;
  policy_revision: number;
  required_checks: Array<string>;
  browser_check_spec?: string;
  /**
   * Traffic this operation assigns to the new deployment.
   */
  traffic_percent: 0;
  deployment_id?: string;
  deployment_status?: string;
  build_id?: string;
  build_status?: string;
  build_cache_status?: 'hit' | 'miss' | 'invalidated' | 'bypassed';
};

