/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Lifecycle and evidence receipt for an isolated PostgreSQL app recovery rehearsal.
 */
export type PostgresAppRehearsal = {
  id: string;
  app: string;
  /**
   * Named source environment recorded for the admitted rehearsal.
   */
  scope?: string;
  /**
   * Project UUID recorded on the rehearsal receipt for a named scope.
   */
  project_id?: string;
  /**
   * Environment UUID retained on this rehearsal receipt.
   */
  environment_id?: string;
  /**
   * Current source review for a named scope. Values are current, changed, and unavailable.
   */
  source_status?: string;
  /**
   * Reason the named source was changed or could not be verified.
   */
  source_code?: string;
  source_database_id: string;
  deployment_id: string;
  point_in_time: string;
  status: string;
  phase: string;
  failure_code?: string;
  failure_phase?: string;
  next_action?: string;
  http_status?: number;
  body_matched?: boolean;
  cleanup: 'pending' | 'complete';
  created_at: string;
  finished_at?: string;
  elapsed_ms?: number;
};

