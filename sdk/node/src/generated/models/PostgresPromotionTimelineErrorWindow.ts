/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresPromotionTimelineSQLStateCounts } from './PostgresPromotionTimelineSQLStateCounts.js';
/**
 * The observed PostgreSQL query errors for one comparison window.
 */
export type PostgresPromotionTimelineErrorWindow = {
  status: string;
  code: string;
  from?: string;
  until?: string;
  retry_at?: string;
  collection_enabled_now?: boolean;
  counts?: PostgresPromotionTimelineSQLStateCounts;
};

