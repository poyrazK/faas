/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RouteReleaseVerdict } from './RouteReleaseVerdict.js';
import type { RouteTrafficWindow } from './RouteTrafficWindow.js';
/**
 * Observed traffic and an optional advisory verdict for an exact baseline and candidate deployment pair.
 */
export type RouteReleaseComparison = {
  baseline_deployment_id: string;
  candidate_deployment_id: string;
  baseline: RouteTrafficWindow;
  candidate: RouteTrafficWindow;
  verdict?: RouteReleaseVerdict;
  /**
   * Digest of the settled comparison evidence.
   */
  evidence_sha256?: string;
};

