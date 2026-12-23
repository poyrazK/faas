/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * An analytics export destination; signing_secret is set only in the response that created a webhook destination.
 */
export type AnalyticsExportDestination = {
  id: string;
  kind: 'bucket' | 'webhook';
  name: string;
  config: Record<string, string>;
  enabled: boolean;
  exported_through_day?: string;
  cursor_event_id: number;
  next_attempt_at: string;
  last_success_at?: string;
  last_error?: string;
  created_at: string;
  signing_secret?: string;
};

