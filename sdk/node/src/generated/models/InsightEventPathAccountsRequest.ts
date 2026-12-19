/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightEventPathsRequest } from './InsightEventPathsRequest.js';
/**
 * Insight event path accounts request.
 */
export type InsightEventPathAccountsRequest = {
  query: InsightEventPathsRequest;
  /**
   * Ordered follow-up events in a branch. An empty prefix starts at the root.
   */
  prefix: Array<string>;
  /**
   * Match accounts with no further event after the prefix. Applies before the third follow-up step.
   */
  terminal?: boolean;
  /**
   * Cursor returned by the previous page (in InsightEventPathAccountsRequest).
   */
  after?: string;
};

