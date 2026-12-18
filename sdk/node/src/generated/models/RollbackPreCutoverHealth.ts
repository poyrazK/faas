/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DatabaseSwitchProbe } from './DatabaseSwitchProbe.js';
/**
 * Attributed GET checks of the prepared revision while its traffic weight is zero. Routing requires fresh evidence for every saved path.
 */
export type RollbackPreCutoverHealth = {
  /**
   * One of pending, checking, passed or failed.
   */
  status: string;
  started_at?: string;
  checked_at?: string;
  probes?: Array<DatabaseSwitchProbe>;
};

