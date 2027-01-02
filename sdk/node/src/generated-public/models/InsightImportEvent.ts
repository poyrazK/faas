/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One past event. customer_id or customer_ref names a customer, subject an end user.
 */
export type InsightImportEvent = {
  name: string;
  at: string;
  subject?: string;
  customer_id?: string;
  /**
   * External reference of the platform tenant the past event belongs to.
   */
  customer_ref?: string;
  value?: number;
  properties?: Record<string, string>;
};

