/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresRestoreSwitchProbe } from './PostgresRestoreSwitchProbe.js';
/**
 * The restore switch phase and independent live application verification.
 */
export type PostgresRestoreSwitchVerification = {
  switch_id: string;
  switch_phase: string;
  app: string;
  app_id: string;
  scope: string;
  deployment_id: string;
  target_database_id?: string;
  rehearsal_run_id?: string;
  /**
   * Stable ID of the recorded verification attempt.
   */
  attempt_id?: string;
  /**
   * Time the verification attempt started.
   */
  attempted_at?: string;
  verification: PostgresRestoreSwitchProbe;
};

