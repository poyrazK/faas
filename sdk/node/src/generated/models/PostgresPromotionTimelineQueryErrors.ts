/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresPromotionTimelineBindingBreakdown } from './PostgresPromotionTimelineBindingBreakdown.js';
import type { PostgresPromotionTimelineErrorWindow } from './PostgresPromotionTimelineErrorWindow.js';
/**
 * Query error counts and breakdowns observed in the promotion windows.
 */
export type PostgresPromotionTimelineQueryErrors = {
  before: PostgresPromotionTimelineErrorWindow;
  after: PostgresPromotionTimelineErrorWindow;
  by_binding?: PostgresPromotionTimelineBindingBreakdown;
};

