/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresPromotionTimelineQueryErrors } from './PostgresPromotionTimelineQueryErrors.js';
import type { PostgresPromotionTimelineSource } from './PostgresPromotionTimelineSource.js';
/**
 * The query and error evidence sources available for a promotion timeline.
 */
export type PostgresPromotionTimelineSources = {
  promotion: PostgresPromotionTimelineSource;
  comparison: PostgresPromotionTimelineSource;
  compute_activity: PostgresPromotionTimelineSource;
  query_errors: PostgresPromotionTimelineQueryErrors;
};

