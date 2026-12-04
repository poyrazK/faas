/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Scoped candidate and readiness of the closed canary comparison.
 */
export type RouteReleaseReviewWindow = {
  app_id: string;
  scope: string;
  environment_id?: string;
  candidate_deployment_id: string;
  status: 'ready' | 'open_window' | 'window_unavailable' | 'missing_baseline' | 'ambiguous_baseline' | 'insufficient_shared_minutes' | 'budgets_unconfigured';
  /**
   * Unique baseline when ready.
   */
  baseline_deployment_id?: string;
  /**
   * Inclusive start of the selected canary window when ready.
   */
  from?: string;
  /**
   * Exclusive end of the selected canary window when ready.
   */
  until?: string;
};

