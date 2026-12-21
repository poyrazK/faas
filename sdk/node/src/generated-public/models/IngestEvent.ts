/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One event for POST /v1/events: a FlagEvent whose customer is named by customer_id or customer_ref.
 */
export type IngestEvent = {
  name: string;
  customer_id?: string;
  /**
   * The platform tenant's external reference.
   */
  customer_ref?: string;
  value?: number;
  at?: string;
  subject?: string;
  properties?: Record<string, string>;
  flags?: Record<string, string>;
};

