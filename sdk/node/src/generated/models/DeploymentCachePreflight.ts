/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DeploymentCachePreflightRoute } from './DeploymentCachePreflightRoute.js';
export type DeploymentCachePreflight = {
  deployment_id: string;
  plan_version: string;
  host: string;
  checked_at: string;
  /**
   * When the privately prepared responses expire.
   */
  prepared_until?: string;
  routes: Array<DeploymentCachePreflightRoute>;
};

