/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseRecoveryCounts } from './ReleaseRecoveryCounts.js';
/**
 * Release recovery progress.
 */
export type ReleaseRecoveryProgress = {
  from: string;
  /**
   * Exclusive end of the seven-day recovery window.
   */
  until: string;
  observed_until: string;
  status: 'tracking' | 'complete' | 'expired';
  counts?: ReleaseRecoveryCounts;
  /**
   * When the final counts were saved.
   */
  finalized_at?: string;
  /**
   * Final share of available accounts that recovered.
   */
  recovery_rate?: number;
  /**
   * Whether the account drill-down can still be computed from retained activity after closeout.
   */
  accounts_available?: boolean;
};

