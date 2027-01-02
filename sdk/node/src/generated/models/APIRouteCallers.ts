/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { APICaller } from './APICaller.js';
/**
 * Who called a changed route in the retained request telemetry.
 */
export type APIRouteCallers = {
  requests: number;
  /**
   * Requests without a customer's key.
   */
  anonymous_requests: number;
  last_called_at?: string;
  customers: Array<APICaller>;
  /**
   * More customers called than are listed.
   */
  truncated?: boolean;
};

