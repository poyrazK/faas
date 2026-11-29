/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ObjectLifecycleScanSummary } from './ObjectLifecycleScanSummary.js';
/**
 * One page of retained lifecycle scan summaries ordered newest first.
 */
export type ObjectLifecycleScanList = {
  items: Array<ObjectLifecycleScanSummary>;
  next_cursor?: string;
};

