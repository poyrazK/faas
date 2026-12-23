/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * An analytics ingest key; key is set only in the response that created it.
 */
export type AnalyticsIngestKey = {
  id: string;
  kind: 'server' | 'browser';
  name: string;
  key_prefix: string;
  allowed_origins: Array<string>;
  created_at: string;
  last_used_at?: string;
  key?: string;
};

