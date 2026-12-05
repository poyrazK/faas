/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RouteReleaseComparison } from './RouteReleaseComparison.js';
import type { RouteTrafficRelease } from './RouteTrafficRelease.js';
/**
 * Release markers for a scoped route window and an optional comparison of two selected deployments.
 */
export type RouteReleaseTraffic = {
  app_id: string;
  scope: string;
  environment_id?: string;
  method: string;
  path: string;
  from: string;
  until: string;
  minimum_requests: number;
  minimum_latency_requests: number;
  releases: Array<RouteTrafficRelease>;
  releases_truncated?: boolean;
  comparison?: RouteReleaseComparison;
};

