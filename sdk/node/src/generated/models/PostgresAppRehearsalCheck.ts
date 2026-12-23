/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresAppRehearsal } from './PostgresAppRehearsal.js';
/**
 * Freshness and outcome of the latest rehearsal for the app's selected database binding.
 */
export type PostgresAppRehearsalCheck = {
  app: string;
  app_id: string;
  scope: string;
  project_id?: string;
  environment_id?: string;
  source_database_id: string;
  passed: boolean;
  status: 'passed' | 'missing' | 'pending' | 'failed' | 'stale' | 'unknown';
  code: string;
  detail: string;
  next_action: string;
  evaluated_at: string;
  max_age_seconds: number;
  /**
   * Qualifying run ID when the check passes.
   */
  evidence_run_id?: string;
  /**
   * Age of the latest completed HTTP evidence when known.
   */
  evidence_age_seconds?: number;
  latest_attempt?: PostgresAppRehearsal;
  last_success?: PostgresAppRehearsal;
};

