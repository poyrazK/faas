/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AnalyticsIdentify } from './AnalyticsIdentify.js';
import type { AnalyticsProfileSet } from './AnalyticsProfileSet.js';
import type { IngestEvent } from './IngestEvent.js';
/**
 * A batch of events sent with an ingest key.
 */
export type IngestEventsRequest = {
  /**
   * 1 to 100 events, or none when the batch carries only identities or profiles.
   */
  events: Array<IngestEvent>;
  /**
   * The sender's clock when it sent this batch. When it is more than a minute off, the events' `at` times are corrected by the difference, so a device with a wrong clock does not lose its events.
   */
  sent_at?: string;
  /**
   * Links of anonymous identifiers to users. Product analytics then counts each anonymous identifier's events as its user's.
   */
  identities?: Array<AnalyticsIdentify>;
  /**
   * Changes to users' profiles, applied after the batch's identities. A browser key changes only profiles that exist: of the subject or of the user it links to.
   */
  profiles?: Array<AnalyticsProfileSet>;
};

