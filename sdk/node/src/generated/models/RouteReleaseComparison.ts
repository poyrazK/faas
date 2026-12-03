/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RouteReleaseVerdict } from './RouteReleaseVerdict.js';
import type { RouteTrafficWindow } from './RouteTrafficWindow.js';
/**
 * Baseline and candidate telemetry with the resulting verdict for the selected route.
 */
export type RouteReleaseComparison = {
  baseline_deployment_id: string;
  candidate_deployment_id: string;
  baseline: RouteTrafficWindow;
  candidate: RouteTrafficWindow;
  verdict?: RouteReleaseVerdict;
};

