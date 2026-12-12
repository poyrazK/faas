/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresMigrationTrafficPhase } from './PostgresMigrationTrafficPhase.js';
/**
 * Baseline and overlapping runtime queries for one candidate migration file.
 */
export type PostgresMigrationTraffic = {
  outcome: 'measured' | 'not_measured';
  /**
   * Machine-readable reason when the workload was not measured.
   */
  code?: string;
  /**
   * Repository-relative filename of the migration that was measured.
   */
  path?: string;
  /**
   * Configured lock timeout for each workload query in milliseconds.
   */
  lock_budget_ms: number;
  baseline?: PostgresMigrationTrafficPhase;
  during?: PostgresMigrationTrafficPhase;
};

