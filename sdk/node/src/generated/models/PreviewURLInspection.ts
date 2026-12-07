/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Select a private preview workload and an app-relative request to inspect.
 */
export type PreviewURLInspection = {
  /**
   * Gregale preview URL including the route or exact dashboard preview deployment link.
   */
  url: string;
  /**
   * App-relative route when using an exact dashboard preview deployment link.
   */
  path?: string;
  method?: 'GET' | 'HEAD';
  /**
   * Capture request diagnostics when issuing the preview URL check.
   */
  trace?: boolean;
  /**
   * Optional app UUIDs restricting the preview root and inspected workload.
   */
  allowed_workload_app_ids?: Array<string>;
};

