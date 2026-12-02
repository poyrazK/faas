/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RouteReleaseReviewRow } from './RouteReleaseReviewRow.js';
import type { RouteTrafficRelease } from './RouteTrafficRelease.js';
/**
 * Advisory results for budgeted routes evaluated across one scoped release pair and settled window.
 */
export type RouteReleaseReview = {
  app_id: string;
  scope: string;
  environment_id?: string;
  baseline_deployment_id?: string;
  candidate_deployment_id: string;
  from: string;
  until: string;
  reason?: 'baseline_unavailable' | 'budgets_unconfigured';
  /**
   * Digest of the settled review evidence when it can be saved.
   */
  evidence_sha256?: string;
  releases: Array<RouteTrafficRelease>;
  routes: Array<RouteReleaseReviewRow>;
};

