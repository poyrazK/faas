/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AnalyticsIdentify } from './AnalyticsIdentify.js';
import type { IngestEvent } from './IngestEvent.js';
/**
 * A batch of events sent with an ingest key.
 */
export type IngestEventsRequest = {
  /**
   * 1 to 100 events, or none when the batch carries only identities.
   */
  events: Array<IngestEvent>;
  /**
   * Links of anonymous identifiers to users. Product analytics then counts each anonymous identifier's events as its user's.
   */
  identities?: Array<AnalyticsIdentify>;
};

