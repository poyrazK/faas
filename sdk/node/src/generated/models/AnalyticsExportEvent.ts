/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One exported analytics event (an NDJSON line).
 */
export type AnalyticsExportEvent = {
  id: number;
  name: string;
  at: string;
  /**
   * Absent on an anonymous visitor's event.
   */
  customer_id?: string;
  subject_hash?: string;
  value: number;
  properties: Record<string, string>;
  flags: Record<string, string>;
  source: 'app' | 'server' | 'browser' | 'request';
};

