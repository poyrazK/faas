/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { IssueBrowserSourceMapUpload } from './IssueBrowserSourceMapUpload.js';
/**
 * Source maps to add to a deployment, at most 16 MiB in one request.
 */
export type PublishIssueBrowserSourceMapsRequest = {
  maps: Array<IssueBrowserSourceMapUpload>;
};

