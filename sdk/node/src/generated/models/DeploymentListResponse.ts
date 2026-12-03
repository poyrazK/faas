/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DeploymentResponse } from './DeploymentResponse.js';
/**
 * Paginated deployment list with a `next_before` cursor for backward pagination.
 */
export type DeploymentListResponse = {
  items: Array<DeploymentResponse>;
  next_before?: string | null;
  /**
   * The app's deployment in the active Production release graph, when requested on an app's first deployment page.
   */
  production_graph_deployment_id?: string;
  /**
   * The app's deployment in the Production canary graph while it is receiving traffic.
   */
  production_graph_candidate_deployment_id?: string;
};

