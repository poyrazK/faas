/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PostgresPromotionTimelineEvent } from './PostgresPromotionTimelineEvent.js';
import type { PostgresPromotionTimelineSnapshot } from './PostgresPromotionTimelineSnapshot.js';
import type { PostgresPromotionTimelineSources } from './PostgresPromotionTimelineSources.js';
import type { PostgresPromotionTimelineWindow } from './PostgresPromotionTimelineWindow.js';
/**
 * A promotion's PostgreSQL observations, release identity and follow-up actions.
 */
export type PostgresPromotionTimeline = {
  promotion_id: string;
  project_id: string;
  project: string;
  environment_id: string;
  environment: string;
  from_environment: string;
  database_id?: string;
  previous_release_id?: string;
  target_release_id?: string;
  scope: 'database_wide';
  checked_at: string;
  before?: PostgresPromotionTimelineWindow;
  after?: PostgresPromotionTimelineWindow;
  sources: PostgresPromotionTimelineSources;
  events: Array<PostgresPromotionTimelineEvent>;
  snapshot?: PostgresPromotionTimelineSnapshot;
};

