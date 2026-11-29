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
   * App slug.
   */
  app: string;
  since: string;
  until: string;
  destinations: Array<AppBlockedEgressDestination>;
  /**
   * More blocked attempts exist than this response summarises; narrow the window or raise the limit.
   */
  truncated: boolean;
};

