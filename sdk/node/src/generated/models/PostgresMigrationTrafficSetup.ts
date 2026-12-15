/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresMigrationTrafficMeasurement } from './PostgresMigrationTrafficMeasurement.js';
/**
 * Advisory activation status for the current PostgreSQL migration workload.
 */
export type PostgresMigrationTrafficSetup = {
  status: 'enabled' | 'pending_base_merge' | 'disabled' | 'invalid' | 'checking' | 'unavailable';
  /**
   * Reason for the traffic setup status.
   */
  code: string;
  /**
   * Repository-relative workload configuration path.
   */
  path?: string;
  revision?: 'base' | 'head';
  next_action: string;
  /**
   * Per-file coverage required by the verified base workload.
   */
  coverage?: 'all_flagged';
  /**
   * Required workload names from the verified base commit.
   */
  workloads?: Array<string>;
  measurement?: PostgresMigrationTrafficMeasurement;
};

