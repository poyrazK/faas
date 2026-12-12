/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseEventRoutingHandlerRetrySelectionSummary } from './ReleaseEventRoutingHandlerRetrySelectionSummary.js';
/**
 * A page of saved handler retry selections for a routing retry batch.
 */
export type ReleaseEventRoutingHandlerRetrySelectionPage = {
  selections: Array<ReleaseEventRoutingHandlerRetrySelectionSummary>;
  next_cursor?: string;
};

