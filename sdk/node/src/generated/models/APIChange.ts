/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { APIRouteCallers } from './APIRouteCallers.js';
/**
 * One change that breaks clients written for the release before.
 */
export type APIChange = {
  /**
   * What changed, such as operation_removed or property_required.
   */
  kind: string;
  method?: string;
  path?: string;
  response_status?: string;
  /**
   * The place in the request or response.
   */
  location?: string;
  summary: string;
  callers?: APIRouteCallers;
};

