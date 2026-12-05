/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Bounded route inventory. With no selector, the app-wide response
 * combines fleet observations and retained discoveries. Scoped reads
 * use deployment-attributed history. Each route label is `"<METHOD> <PATH>"`
 * from before edge rewrites, or the reserved `"__route_other__"` bucket
 * for unclassified requests and routes beyond the observation limit.
 * Collector counts describe the fleet observations. When observations
 * are unavailable, retained routes may still be present.
 *
 */
export type AppRoutesResponse = {
  scope?: string;
  project_id?: string;
  environment_id?: string;
  /**
   * Source of the observation window, such as fleet_metrics, gateway_snapshot, or deployment_attributed_history.
   */
  coverage?: string;
  window_start?: string;
  window_end?: string;
  slug: string;
  app_id?: string;
  routes: Array<string>;
  /**
   * Subset of routes supplied only by the durable discovery catalog.
   */
  retained_only_routes?: Array<string>;
  source: 'live' | 'partial' | 'unavailable';
  /**
   * Active scrape-ready compute route collectors in the registry.
   */
  collectors_expected: number;
  /**
   * Expected collectors with a current successful Prometheus scrape.
   */
  collectors_healthy: number;
  /**
   * True when a route source is known to have been truncated.
   *
   */
  cap_hit: boolean;
  /**
   * The observed route inventory was truncated.
   */
  observed_cap_hit?: boolean;
  /**
   * The durable discovery catalog was truncated.
   */
  retained_cap_hit?: boolean;
};

