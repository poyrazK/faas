/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DeploymentResponse } from './DeploymentResponse.js';
/**
 * Pass next_cursor unchanged as before on the same endpoint. Use
 * next_before only for older servers that omit next_cursor. If both
 * are absent, the page is terminal. A full final page can be followed
 * by an empty page. A snapshot pins insertion membership only.
 * Visibility and deployment state are evaluated on each page.
 *
 */
export type DeploymentListResponse = {
  items: Array<DeploymentResponse>;
  next_before?: string | null;
  /**
   * Opaque boundary including the last visible deployment's creation time and ID.
   */
  next_cursor?: string;
  /**
   * Opaque insertion snapshot bound to the account, app and filters. Omitted for live history.
   */
  snapshot?: string;
  /**
   * True when the app history API applies a status, environment, since or until filter. Omitted for unfiltered and commit-only requests.
   */
  filters_applied?: boolean;
  /**
   * The app's deployment in the active Production release graph, when requested on an app's first deployment page.
   */
  production_graph_deployment_id?: string;
  /**
   * The app's deployment in the Production canary graph while it is receiving traffic.
   */
  production_graph_candidate_deployment_id?: string;
};

