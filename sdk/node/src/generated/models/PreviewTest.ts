/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PreviewTestReport } from './PreviewTestReport.js';
/**
 * One test of a preview and what the agent found.
 */
export type PreviewTest = {
  id: string;
  app: string;
  pull_request: number;
  state: 'queued' | 'running' | 'passed' | 'problems' | 'failed' | 'cancelled';
  /**
   * Why the test failed or still waits.
   */
  detail?: string;
  /**
   * The release that was tested.
   */
  deployment_id?: string;
  commit_sha?: string;
  tasks: Array<string>;
  report: PreviewTestReport;
  sandbox_id?: string;
  /**
   * The browser run that did the test.
   */
  run_id?: string;
  /**
   * Empty for a test that started by itself.
   */
  requested_by?: string;
  /**
   * The comment on the pull request.
   */
  comment_url?: string;
  created_at: string;
  started_at?: string;
  finished_at?: string;
};

