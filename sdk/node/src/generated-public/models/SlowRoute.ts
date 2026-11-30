/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One route and its requests over the latency budget.
 */
export type SlowRoute = {
  app: string;
  route: string;
  method: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE' | 'HEAD' | 'OPTIONS' | 'OTHER';
  requests: number;
  over_budget: number;
  breach_rate_pct: number;
  over_budget_after_wake: number;
  /**
   * Over-budget requests without reliable execution-path evidence.
   */
  over_budget_unknown: number;
  observed_wakes: number;
};

