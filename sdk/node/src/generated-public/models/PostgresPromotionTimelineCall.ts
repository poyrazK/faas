/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresPromotionTimelineArguments } from './PostgresPromotionTimelineArguments.js';
/**
 * A tool call for opening the exact PostgreSQL evidence for a promotion.
 */
export type PostgresPromotionTimelineCall = {
  tool: 'gregale_get_postgres_promotion_timeline';
  arguments: PostgresPromotionTimelineArguments;
};

