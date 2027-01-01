/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One version's share of a hosted agent's statistics. Times are in milliseconds and spend is in thousandths of a cent.
 */
export type HostedAgentVersionStats = {
  version: number;
  runs: number;
  succeeded: number;
  failed: number;
  model_spend_millicents: number;
  model_calls: number;
  p50_ms: number;
  p95_ms: number;
  looped?: number;
};

