/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RouteReleaseReviewRow } from './RouteReleaseReviewRow.js';
/**
 * Versioned review results and the exact scoped release pair and window that produced them.
 */
export type RouteReleaseReviewEvidence = {
  version: number;
  app_id: string;
  scope: string;
  environment_id?: string;
  baseline_deployment_id: string;
  candidate_deployment_id: string;
  from: string;
  until: string;
  routes: Array<RouteReleaseReviewRow>;
};

