/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightEventPathBranch } from './InsightEventPathBranch.js';
import type { InsightEventPathsRequest } from './InsightEventPathsRequest.js';
/**
 * Insight event paths.
 */
export type InsightEventPaths = {
  query: InsightEventPathsRequest;
  root: InsightEventPathBranch;
  /**
   * Accounts whose first starting event does not yet have a complete 30-minute window.
   */
  open_windows: number;
};

