/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AnalyticsIdentify } from './AnalyticsIdentify.js';
import type { FlagEvent } from './FlagEvent.js';
import type { FlagExposure } from './FlagExposure.js';
/**
 * A batch of runtime conversion events.
 */
export type FlagEventsRequest = {
  /**
   * 1 to 100 events, or none when the batch carries only exposures or identities.
   */
  events?: Array<FlagEvent>;
  exposures?: Array<FlagExposure>;
  /**
   * Identities an app reports for its signed-in users, linking each anonymous identifier to a user for product analytics.
   */
  identities?: Array<AnalyticsIdentify>;
};

