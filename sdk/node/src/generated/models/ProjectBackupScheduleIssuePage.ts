/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectBackupScheduleHistoryItem } from './ProjectBackupScheduleHistoryItem.js';
/**
 * A page of tracked schedule changes currently requiring investigation.
 */
export type ProjectBackupScheduleIssuePage = {
  project: string;
  project_id: string;
  /**
   * First-run failures, unavailable evidence, or overdue pending runs for current reviewed schedule revisions.
   */
  items: Array<ProjectBackupScheduleHistoryItem>;
  /**
   * Opaque token for the next page of schedule candidates.
   */
  next_cursor?: string;
  /**
   * Whether this page includes every issue in its candidate range. The API returns true. MCP may omit entries outside consent.
   */
  coverage_complete: boolean;
};

