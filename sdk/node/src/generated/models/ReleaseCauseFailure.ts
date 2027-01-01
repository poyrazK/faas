/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * An error the release before did not raise, or a route that got worse.
 */
export type ReleaseCauseFailure = {
  kind: 'error' | 'failing_route' | 'slow_route';
  title: string;
  issue_id?: string;
  events?: number;
  file?: string;
  line?: number;
  route?: string;
  requests?: number;
  server_errors?: number;
  p95_ms?: number;
  baseline_p95_ms?: number;
};

