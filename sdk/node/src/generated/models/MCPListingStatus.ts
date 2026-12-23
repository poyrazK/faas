/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { MCPListingIncident } from './MCPListingIncident.js';
import type { MCPListingStatusDay } from './MCPListingStatusDay.js';
import type { MCPListingStatusSpan } from './MCPListingStatusSpan.js';
/**
 * The server's record from customers' real calls, when the seller shows it: percentages and latency only, never call counts.
 */
export type MCPListingStatus = {
  window: MCPListingStatusSpan;
  /**
   * The last 90 UTC days, oldest first.
   */
  days: Array<MCPListingStatusDay>;
  incident?: MCPListingIncident;
};

