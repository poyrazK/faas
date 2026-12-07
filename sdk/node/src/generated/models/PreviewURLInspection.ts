/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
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
   * Capture request diagnostics for this preview response.
   */
  trace?: boolean;
  /**
   * Optional app UUIDs that restrict both the preview root and selected workload.
   */
  allowed_workload_app_ids?: Array<string>;
};

