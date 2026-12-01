/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ManagedPostgresRestoreRange } from './ManagedPostgresRestoreRange.js';
/**
 * Evidence about restore bounds from the single-database metadata read. Provider retention settings establish a time limit. Recovering data at a given point is verified by restoring a copy.
 */
export type ManagedPostgresRestoreReadiness = {
  status: 'available' | 'limited' | 'unknown' | 'unavailable';
  /**
   * Stable reason for the restore readiness status.
   */
  code: string;
  /**
   * Explanation of the provider observation or source eligibility.
   */
  detail: string;
  configured_window_seconds: number;
  /**
   * The smaller of the configured and observed retention windows. Zero means provider restore history is disabled.
   */
  effective_window_seconds?: number;
  range?: ManagedPostgresRestoreRange;
  /**
   * When the provider retention lookup completed successfully.
   */
  observed_at?: string;
};

