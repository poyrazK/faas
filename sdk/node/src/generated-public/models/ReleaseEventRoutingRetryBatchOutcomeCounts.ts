/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Mutually exclusive outcome counts for the selected items.
 */
export type ReleaseEventRoutingRetryBatchOutcomeCounts = {
  total: number;
  /**
   * The exact subscriber invocation succeeded.
   */
  succeeded: number;
  routing_failed: number;
  /**
   * The exact subscriber invocation failed, was dead-lettered, expired, or was superseded.
   */
  handler_failed: number;
  /**
   * Cancelled by an operator, during routing, or in the subscriber.
   */
  cancelled: number;
  filtered: number;
  /**
   * Stopped before requeueing for a reason other than cancellation.
   */
  stopped: number;
  /**
   * The exact attempt has settled with missing or inconclusive evidence.
   */
  unavailable: number;
};

