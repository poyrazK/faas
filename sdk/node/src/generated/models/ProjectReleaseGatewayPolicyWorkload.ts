/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseDiffRoutePolicy } from './ReleaseDiffRoutePolicy.js';
export type ProjectReleaseGatewayPolicyWorkload = {
  app_id: string;
  app_slug: string;
  baseline_version?: number;
  target_version?: number;
  diff: ReleaseDiffRoutePolicy;
};

