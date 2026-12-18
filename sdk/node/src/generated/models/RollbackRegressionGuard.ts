/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Relative comparison decision for an acknowledged partial rollback split.
 */
export type RollbackRegressionGuard = {
  /**
   * One of checking, passed or failed.
   */
  status: string;
  reason?: string;
  method?: string;
  path?: string;
  /**
   * The affected signal, either 5xx or p95, when available.
   */
  metric?: string;
  /**
   * The routing generation whose gateways acknowledged the split.
   */
  route_generation?: number;
  /**
   * The gateway acknowledgement time that anchors both comparison windows.
   */
  observe_after?: string;
  /**
   * Inclusive start of the extended comparison windows, when used.
   */
  window_start?: string;
  /**
   * Exclusive end of the extended comparison windows, when used.
   */
  window_end?: string;
};

