/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { IssueBrowserEventsDropped } from './IssueBrowserEventsDropped.js';
/**
 * How many events of a batch were kept and dropped.
 */
export type IssueBrowserEventsResponse = {
  accepted: number;
  dropped: IssueBrowserEventsDropped;
};

