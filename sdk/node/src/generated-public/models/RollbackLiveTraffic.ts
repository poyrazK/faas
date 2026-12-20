/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Restored production route checks over two consecutive one-minute windows. Latency evidence identifies a breached route or the route closest to its p95 budget on success.
 */
export type RollbackLiveTraffic = {
  /**
   * One of pending, checking, passed, failed, skipped or stopped. A withdrawn stage may be stopped before enough traffic arrives.
   */
  status: string;
  /**
   * Require p95 verification in addition to any configured 5xx budgets.
   */
  verify_latency?: boolean;
  monitor_revision: number;
  reason?: string;
  route_generation?: number;
  deadline?: string;
  checked_at?: string;
  observe_after?: string;
  window_start?: string;
  window_end?: string;
  method?: string;
  path?: string;
  max_5xx_rate_bps?: number;
  requests?: Array<number>;
  server_errors?: Array<number>;
  max_p95_ms?: number;
  /**
   * Estimated p95 in milliseconds for each window, oldest first.
   */
  p95_latency_ms?: Array<number>;
  /**
   * Eligible request counts corresponding to the two p95 values.
   */
  latency_requests?: Array<number>;
};

