/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresMigrationRehearsal } from './PostgresMigrationRehearsal.js';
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
  status: 'checking' | 'waiting' | 'queued' | 'running' | 'passed' | 'failed' | 'blocked' | 'stale' | 'expired' | 'inactive' | 'skipped' | 'unverified';
  code?: string;
  /**
   * Retained run for the current pair when available.
   */
  run?: PostgresMigrationRehearsal;
};

