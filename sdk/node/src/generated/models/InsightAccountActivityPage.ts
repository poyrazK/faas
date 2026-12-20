/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { InsightAccountActivityEvent } from './InsightAccountActivityEvent.js';
/**
 * Insight account activity page.
 */
export type InsightAccountActivityPage = {
  /**
   * Inclusive start of the available activity window.
   */
  from: string;
  /**
   * Exclusive end of the available activity window.
   */
  until: string;
  events: Array<InsightAccountActivityEvent>;
  /**
   * Cursor for the next older page in the same query.
   */
  next_cursor?: string;
};

