/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseEventRoutingRetryBatchSummary } from './ReleaseEventRoutingRetryBatchSummary.js';
/**
 * A page of routing retry batches saved for an incident.
 */
export type ReleaseEventRoutingRetryBatchPage = {
  batches: Array<ReleaseEventRoutingRetryBatchSummary>;
  next_cursor?: string;
};

