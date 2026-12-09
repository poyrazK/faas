/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresMigrationLockProbe } from './PostgresMigrationLockProbe.js';
import type { PostgresMigrationLockRisk } from './PostgresMigrationLockRisk.js';
import type { PostgresMigrationRehearsal } from './PostgresMigrationRehearsal.js';
import type { PostgresMigrationTraffic } from './PostgresMigrationTraffic.js';
import type { PostgresMigrationTrafficBudget } from './PostgresMigrationTrafficBudget.js';
import type { PostgresMigrationTrafficCoverage } from './PostgresMigrationTrafficCoverage.js';
import type { PostgresMigrationTrafficSetup } from './PostgresMigrationTrafficSetup.js';
import type { PostgresMigrationTrafficWorkload } from './PostgresMigrationTrafficWorkload.js';
import type { PostgresMigrationWriterCompatibility } from './PostgresMigrationWriterCompatibility.js';
/**
 * Live commit-pair projection for one app's tracked GitHub pull request.
 */
export type PostgresMigrationPullRequest = {
  /**
   * Slug of the app that tracks this pull request.
   */
  app: string;
  pr: number;
  /**
   * Current base branch commit when verified.
   */
  base_sha?: string;
  /**
   * Current candidate commit when verified.
   */
  head_sha?: string;
  /**
   * Repository-relative app directory for the current completed run. The repository root is a dot.
   */
  app_root?: string;
  status: 'checking' | 'waiting' | 'queued' | 'running' | 'passed' | 'failed' | 'blocked' | 'stale' | 'expired' | 'inactive' | 'skipped' | 'unverified';
  code?: string;
  /**
   * Retained run for the current pair when available.
   */
  run?: PostgresMigrationRehearsal;
  /**
   * Optional advisory findings for the current verified pair.
   */
  lock_risks?: Array<PostgresMigrationLockRisk>;
  /**
   * Additional advisory findings were omitted.
   */
  lock_risks_truncated?: boolean;
  /**
   * Advisory evidence from the current pair's opt-in synthetic writer probe.
   */
  lock_probe?: PostgresMigrationLockProbe;
  /**
   * Workload activation and measurement guidance for the verified pair.
   */
  traffic_setup?: PostgresMigrationTrafficSetup;
  /**
   * Advisory workload observations for the current pair.
   */
  traffic?: PostgresMigrationTraffic;
  /**
   * Decision for the synthetic workload and trusted base policy on the verified pair.
   */
  traffic_budget?: PostgresMigrationTrafficBudget;
  /**
   * Per-file evidence for the current verified pair when its base opts into coverage across flagged files.
   */
  traffic_coverage?: PostgresMigrationTrafficCoverage;
  /**
   * Named workload results on separate disposable databases for the current verified pair.
   */
  traffic_workloads?: Array<PostgresMigrationTrafficWorkload>;
  /**
   * Advisory staged writer evidence for the current commit pair on a separate disposable database.
   */
  writer_compatibility?: PostgresMigrationWriterCompatibility;
};

