/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The public URL to inspect without contacting the application.
 */
export type CacheInspectRequest = {
  /**
   * The app hostname or a verified production custom domain. Defaults to the app hostname.
   */
  host?: string;
  /**
   * Exact escaped request path and optional query.
   */
  path: string;
};

