/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Retention release accounts request.
 */
export type RetentionReleaseAccountsRequest = {
  /**
   * Flag variant row from this review.
   */
  breakdown: string;
  outcome: 'returned' | 'missed';
  /**
   * Cursor from the previous page (in RetentionReleaseAccountsRequest).
   */
  after?: string;
};

