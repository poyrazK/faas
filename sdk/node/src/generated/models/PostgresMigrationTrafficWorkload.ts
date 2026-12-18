/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresMigrationTraffic } from './PostgresMigrationTraffic.js';
import type { PostgresMigrationTrafficBudget } from './PostgresMigrationTrafficBudget.js';
import type { PostgresMigrationTrafficCoverage } from './PostgresMigrationTrafficCoverage.js';
/**
 * The name, evidence and repeatable replay inputs for a synthetic traffic workload.
 */
export type PostgresMigrationTrafficWorkload = {
  name: string;
  status: 'passed' | 'failed' | 'unmeasured';
  /**
   * Repository-relative migration filename when probing one file.
   */
  path?: string;
  traffic?: PostgresMigrationTraffic;
  traffic_coverage?: PostgresMigrationTrafficCoverage;
  budget?: PostgresMigrationTrafficBudget;
  /**
   * Commit-pinned local replay arguments for a confirmed failure of this workload.
   */
  replay_args?: Array<string>;
};

