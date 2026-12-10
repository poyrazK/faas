/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresPromotionTimelineBindingGroup } from './PostgresPromotionTimelineBindingGroup.js';
/**
 * Recorded query errors grouped by binding for a promotion comparison.
 */
export type PostgresPromotionTimelineBindingBreakdown = {
  /**
   * Binding groups and the unattributed group whose retained counts sum to the corresponding database-wide totals.
   */
  groups: Array<PostgresPromotionTimelineBindingGroup>;
};

