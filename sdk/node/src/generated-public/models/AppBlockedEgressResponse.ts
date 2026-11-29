/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AppBlockedEgressDestination } from './AppBlockedEgressDestination.js';
/**
 * Destinations an app tried to reach and the egress policy blocked.
 */
export type AppBlockedEgressResponse = {
  /**
   * Slug of the app whose blocked connections are listed.
   */
  app: string;
  since: string;
  until: string;
  destinations: Array<AppBlockedEgressDestination>;
  /**
   * Number of blocked destinations in the window.
   */
  total: number;
  /**
   * More destinations were blocked than `destinations` holds; raise `limit` to see the rest.
   */
  truncated: boolean;
};

