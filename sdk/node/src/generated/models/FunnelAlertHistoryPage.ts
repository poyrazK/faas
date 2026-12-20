/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { FunnelAlertHistoryEntry } from './FunnelAlertHistoryEntry.js';
/**
 * Funnel alert history page.
 */
export type FunnelAlertHistoryPage = {
  entries: Array<FunnelAlertHistoryEntry>;
  /**
   * Pass as before to fetch the next page.
   */
  next_cursor?: string;
};

