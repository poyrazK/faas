/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PreviewBrowserWorkload } from './PreviewBrowserWorkload.js';
/**
 * A short-lived access grant scoped to one preview workload release.
 */
export type PreviewBrowserAccess = (PreviewBrowserWorkload & {
  access_url: string;
  /**
   * App-relative path for the exact deployment identity probe.
   */
  probe_path?: string;
});

