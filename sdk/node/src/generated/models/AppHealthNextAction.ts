/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Exact evidence target for a read-only follow-up. Request selectors require debugger access.
 */
export type AppHealthNextAction = {
  kind: 'request_evidence' | 'deployment_build_logs';
  deployment_id: string;
  /**
   * Retained telemetry row ID for request evidence.
   */
  request_id?: string;
};

