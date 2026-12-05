/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A deployment release marker with its configured traffic weight when the deployment is live.
 */
export type RouteTrafficRelease = {
  deployment_id: string;
  revision?: number;
  commit_sha?: string;
  status: string;
  /**
   * Current configured weight for a live release.
   */
  traffic_percent?: number;
  marker_at: string;
  marker_kind: 'rollout_started' | 'promoted' | 'created';
};

