/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Identifies the original event receipt and acceptance time to watch.
 */
export type ReleaseEventRoutingReceiptWatchRequest = {
  event_source: string;
  event_id: string;
  /**
   * Exact platform acceptance timestamp from the reviewed receipt.
   */
  expected_accepted_at: string;
};

