/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseDiffActivationItem } from './ReleaseDiffActivationItem.js';
import type { ReleaseDiffActivationSide } from './ReleaseDiffActivationSide.js';
/**
 * A page of recorded serving events for the deployment being compared.
 */
export type ReleaseDiffActivationPage = {
  target: ReleaseDiffActivationSide;
  items: Array<ReleaseDiffActivationItem>;
  /**
   * Cursor for the next page when more receipts exist.
   */
  next_after?: string;
};

