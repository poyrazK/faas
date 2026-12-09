/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ManagedPostgresErrorHistoryExactWindow } from './ManagedPostgresErrorHistoryExactWindow.js';
import type { PostgresPromotionTimelineSQLStateCounts } from './PostgresPromotionTimelineSQLStateCounts.js';
/**
 * The binding-specific counts recorded in one observation window.
 */
export type PostgresPromotionTimelineBindingWindow = {
  counts: PostgresPromotionTimelineSQLStateCounts;
  follow_up?: ManagedPostgresErrorHistoryExactWindow;
};

