/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The outcome of a reviewed comparison canary advance approved in the browser.
 */
export type ComparisonApprovalExecution = {
  status: 'queued' | 'applying' | 'applied' | 'stale' | 'blocked' | 'expired';
  /**
   * The retained traffic change audit ID when applied.
   */
  audit_id?: string;
  /**
   * The problem code when execution is stale or blocked.
   */
  code?: string;
};

