/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ObjectLifecycleDeletionEntry } from './ObjectLifecycleDeletionEntry.js';
/**
 * One page of retained object and version deletion receipts for a lifecycle scan.
 */
export type ObjectLifecycleDeletionList = {
  items: Array<ObjectLifecycleDeletionEntry>;
  next_cursor?: string;
};

