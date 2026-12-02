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
  status: 'ready' | 'open_window' | 'window_unavailable' | 'missing_baseline' | 'ambiguous_baseline';
  /**
   * Unique baseline when ready.
   */
  baseline_deployment_id?: string;
  /**
   * Inclusive start of the observed overlap when ready.
   */
  from?: string;
  /**
   * Exclusive end of the observed overlap when ready.
   */
  until?: string;
};

