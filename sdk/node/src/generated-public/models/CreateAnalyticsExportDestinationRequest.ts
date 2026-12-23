/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Creates a bucket or webhook export. A bucket needs endpoint, bucket, access_key_id and secret_access_key; a webhook needs url.
 */
export type CreateAnalyticsExportDestinationRequest = {
  kind: 'bucket' | 'webhook';
  name: string;
  endpoint?: string;
  region?: string;
  bucket?: string;
  prefix?: string;
  access_key_id?: string;
  secret_access_key?: string;
  url?: string;
};

