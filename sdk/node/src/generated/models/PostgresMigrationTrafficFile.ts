/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresMigrationTraffic } from './PostgresMigrationTraffic.js';
import type { PostgresMigrationTrafficBudget } from './PostgresMigrationTrafficBudget.js';
/**
 * Classification and traffic evidence for one repository-relative migration file.
 */
export type PostgresMigrationTrafficFile = {
  path: string;
  status: 'passed' | 'failed' | 'unmeasured';
  /**
   * Machine-readable measurement or budget reason.
   */
  code: string;
  traffic?: PostgresMigrationTraffic;
  budget?: PostgresMigrationTrafficBudget;
};

