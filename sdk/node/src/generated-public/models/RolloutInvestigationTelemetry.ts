/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Availability of exact-request evidence and bounded counts collected by the investigator.
 */
export type RolloutInvestigationTelemetry = {
  status: 'available' | 'unavailable' | 'not_captured' | 'not_retained' | 'expired';
  log_count: number;
  span_count: number;
  /**
   * Authenticated debugger API path for the exact failed request.
   */
  evidence_path?: string;
  /**
   * Signed-in debugger path for the exact failed request.
   */
  dashboard_path?: string;
  expires_at?: string;
};

