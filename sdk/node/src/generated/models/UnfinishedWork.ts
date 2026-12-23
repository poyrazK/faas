/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { UnfinishedItem } from './UnfinishedItem.js';
/**
 * Deploy flows left in progress, and the approvals, schedules and promotions they wait on.
 */
export type UnfinishedWork = {
  items: Array<UnfinishedItem>;
  /**
   * More unfinished work exists than the list shows.
   */
  truncated?: boolean;
};

