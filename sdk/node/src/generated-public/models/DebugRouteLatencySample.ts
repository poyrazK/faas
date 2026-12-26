/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One retained request with its deployment and measured latency.
 */
export type DebugRouteLatencySample = {
  request_id: string;
  deployment_id: string;
  status: number;
  received_at: string;
  latency_ms: number;
};

