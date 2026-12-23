/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseFunnelDropOffRequest } from './ReleaseFunnelDropOffRequest.js';
/**
 * Release funnel drop off accounts request.
 */
export type ReleaseFunnelDropOffAccountsRequest = (ReleaseFunnelDropOffRequest & {
  period: 'before' | 'after';
  /**
   * Path event name, an empty string for no further events, or (other) for other events.
   */
  event: string;
  /**
   * Opaque account cursor from the previous page.
   */
  after?: string;
});

