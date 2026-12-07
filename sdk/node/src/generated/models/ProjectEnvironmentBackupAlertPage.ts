/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectEnvironmentBackupAlertItem } from './ProjectEnvironmentBackupAlertItem.js';
export type ProjectEnvironmentBackupAlertPage = {
  items: Array<ProjectEnvironmentBackupAlertItem>;
  /**
   * Whether every recorded candidate on this page could be evaluated.
   */
  coverage_complete: boolean;
  /**
   * Cursor for the next page of candidates.
   */
  next_cursor?: string;
};

