/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Normalized server-side filters echoed by a request telemetry page.
 */
export type DebugTelemetryListFilters = {
  /**
   * Requested route label.
   */
  route?: string;
  exact_route?: boolean;
  warm_only?: boolean;
  deployment_id?: string;
  status?: number;
  method?: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE' | 'HEAD' | 'OPTIONS' | 'OTHER';
  min_status?: number;
  cold_boot?: boolean;
  /**
   * Consumer UUID, or __anonymous__ for anonymous traffic.
   */
  consumer_id?: string;
  min_latency_ms?: number;
};

