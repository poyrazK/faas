/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectEnvironmentBackupCoverageItem } from './ProjectEnvironmentBackupCoverageItem.js';
/**
 * A page of backup coverage verdicts for selected environments.
 */
export type ProjectEnvironmentBackupCoveragePage = {
  items: Array<ProjectEnvironmentBackupCoverageItem>;
  /**
   * Number of visible rows per status on this page.
   */
  counts: Record<string, number>;
  observed_at: string;
  /**
   * Whether the page's protected environment inventory is complete.
   */
  coverage_complete: boolean;
  next_cursor?: string;
};

