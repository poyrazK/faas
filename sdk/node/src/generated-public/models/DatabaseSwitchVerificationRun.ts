/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DatabaseSwitchProbe } from './DatabaseSwitchProbe.js';
/**
 * A production verification attempt with its outcome, observation window, and latest probe results.
 */
export type DatabaseSwitchVerificationRun = {
  id: string;
  /**
   * One of checking, passed, failed or skipped.
   */
  status: string;
  started_at: string;
  finished_at?: string;
  stable_since?: string;
  rounds: number;
  /**
   * Current streak of successful rounds.
   */
  successes: number;
  code?: string;
  /**
   * Observations from the latest round.
   */
  probes?: Array<DatabaseSwitchProbe>;
  last_failure?: DatabaseSwitchProbe;
};

