/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One page change or failed request shortly before the error.
 */
export type IssueBrowserActivity = {
  occurred_at: string;
  kind: 'navigation' | 'request';
  /**
   * Path only; a query string or fragment is removed.
   */
  path: string;
  /**
   * Request method in capitals; required for a request.
   */
  method?: string;
  /**
   * Response status; 0 or absent when no response arrived.
   */
  status?: number;
};

