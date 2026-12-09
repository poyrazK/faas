/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectBackupScheduleHistoryItem } from './ProjectBackupScheduleHistoryItem.js';
/**
 * A page of reviewed backup schedule changes with first-run evidence.
 */
export type ProjectBackupScheduleHistoryPage = {
  project: string;
  project_id: string;
  items: Array<ProjectBackupScheduleHistoryItem>;
  /**
   * Opaque token for the next page.
   */
  next_cursor?: string;
  /**
   * Whether this page includes every entry in scope for its range. The API returns true. MCP may omit entries outside consent.
   */
  coverage_complete: boolean;
};

