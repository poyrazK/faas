/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseFunnelDropOffRequest } from './ReleaseFunnelDropOffRequest.js';
/**
 * Create release recovery request.
 */
export type CreateReleaseRecoveryRequest = (ReleaseFunnelDropOffRequest & {
  name: string;
  /**
   * After-release next-event path name, (other), or empty for no further events.
   */
  event: string;
  /**
   * Most recent account count shown for this path.
   */
  expected_accounts: number;
});

