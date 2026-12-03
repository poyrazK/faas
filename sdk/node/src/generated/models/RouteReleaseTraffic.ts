/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RouteReleaseComparison } from './RouteReleaseComparison.js';
import type { RouteTrafficRelease } from './RouteTrafficRelease.js';
/**
 * Release markers and any requested deployment comparison for one route and scope.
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

