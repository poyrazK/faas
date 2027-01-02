/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AnalyticsIdentitiesResult } from './AnalyticsIdentitiesResult.js';
import type { AnalyticsProfilesResult } from './AnalyticsProfilesResult.js';
/**
 * Accepted and dropped events of a batch, and the month's event usage except to a browser key.
 */
export type FlagEventsResponse = {
  accepted: number;
  /**
   * Exposures that matched a running subject experiment of an active customer.
   */
  exposures?: number;
  identities?: AnalyticsIdentitiesResult;
  profiles?: AnalyticsProfilesResult;
  dropped: {
    /**
     * Over the monthly event quota.
     */
    quota: number;
    /**
     * Not an active platform tenant of the account.
     */
    unknown_customer: number;
    /**
     * A new event name over the environment's name bound.
     */
    name_limit: number;
    /**
     * Invalid name or value, or a time outside the accepted window.
     */
    invalid: number;
    /**
     * Browser events of a visitor that says it is automated. Left out when 0.
     */
    bot?: number;
  };
  month?: {
    limit: number;
    accepted: number;
    dropped: number;
  };
};

