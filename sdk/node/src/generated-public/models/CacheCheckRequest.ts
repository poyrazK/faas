/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type CacheCheckRequest = {
  /**
   * The app's Gregale hostname or a verified custom domain attached to the app. Defaults to the Gregale hostname.
   */
  host?: string;
  /**
   * The concrete path and optional query string on the selected hostname.
   */
  path: string;
  method?: 'GET' | 'HEAD';
};

