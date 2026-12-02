/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RouteReleaseComparison } from './RouteReleaseComparison.js';
/**
 * Versioned route, scope, window, and comparison data captured for a saved verdict.
 */
export type RouteReleaseVerdictEvidence = {
  version: number;
  app_id: string;
  scope: string;
  environment_id?: string;
  method: string;
  path: string;
  from: string;
  until: string;
  comparison: RouteReleaseComparison;
};

