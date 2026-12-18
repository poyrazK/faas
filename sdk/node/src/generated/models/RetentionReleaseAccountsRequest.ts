/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type RetentionReleaseAccountsRequest = {
  /**
   * Flag variant row from this review.
   */
  breakdown: string;
  outcome: 'returned' | 'missed';
  /**
   * Cursor from the previous page.
   */
  after?: string;
};

