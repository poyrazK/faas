/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Rule metadata and the captured numeric rate for throttle rules. Hostnames, header conditions, and raw actions are excluded.
 */
export type ReleaseDiffRouteRule = {
  kind: string;
  match_path?: string;
  match_methods?: Array<string>;
  host_scoped: boolean;
  header_condition_count: number;
  priority: number;
  enabled: boolean;
  validation_mode?: 'observe' | 'warn' | 'block';
  requests_per_second?: number;
};

