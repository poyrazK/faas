/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Result of verifying the restored binding and rehearsed HTTP response.
 */
export type PostgresRestoreSwitchProbe = {
  status: 'passed' | 'failed' | 'pending' | 'stale' | 'unavailable';
  /**
   * Machine-readable reason for the restore switch probe outcome.
   */
  code: string;
  detail: string;
  /**
   * Stable follow-up action when verification cannot pass.
   */
  next_action?: string;
  environment_key?: string;
  checked_at?: string;
  http_status?: number;
  /**
   * Exact response digest comparison result.
   */
  content_check?: string;
  /**
   * Opaque fingerprint of the configuration and restored binding observed by the probe.
   */
  target_fingerprint?: string;
};

