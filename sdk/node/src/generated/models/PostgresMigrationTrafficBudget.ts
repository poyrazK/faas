/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Decision for the sampled read and write against the required candidate migration files.
 */
export type PostgresMigrationTrafficBudget = {
  status: 'pending' | 'passed' | 'failed' | 'insufficient_evidence';
  /**
   * Machine-readable reason for the decision.
   */
  code: string;
  next_action: string;
  /**
   * Repository-relative migration filename for a violation.
   */
  path?: string;
  /**
   * Named workload responsible for the aggregate decision.
   */
  workload?: string;
  operation?: 'read' | 'write';
  /**
   * Workload lock timeout or configured extra latency limit in milliseconds.
   */
  limit_ms?: number;
  /**
   * Observed extra elapsed time over baseline for a latency violation.
   */
  observed_ms?: number;
};

