/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PreviewBrowserAccess } from './PreviewBrowserAccess.js';
import type { PreviewBrowserCheck } from './PreviewBrowserCheck.js';
/**
 * A private browser check and its temporary access URLs when the check starts.
 */
export type PreviewBrowserCheckGrant = {
  check: PreviewBrowserCheck;
  access_url?: string;
  /**
   * App-relative identity probe path for the grant's single deployment.
   */
  probe_path?: string;
  workload_access?: Array<PreviewBrowserAccess>;
};

