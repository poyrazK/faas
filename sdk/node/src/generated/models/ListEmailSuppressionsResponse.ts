/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { EmailSuppression } from './EmailSuppression.js';
/**
 * One page of suppressed addresses in address order.
 */
export type ListEmailSuppressionsResponse = {
  suppressions: Array<EmailSuppression>;
  /**
   * Cursor for the next page of suppressions; pass it as after.
   */
  next?: string;
};

