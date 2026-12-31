/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Events that were not kept: malformed, not the page's own (a browser extension, or a script the browser hides), or over the app's limits.
 */
export type IssueBrowserEventsDropped = {
  invalid: number;
  filtered: number;
  limit: number;
};

