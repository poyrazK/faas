/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Creates an analytics ingest key.
 */
export type CreateAnalyticsIngestKeyRequest = {
  kind: 'server' | 'browser';
  name: string;
  /**
   * Browser keys only: 1 to 10 origins, scheme://host[:port].
   */
  allowed_origins?: Array<string>;
};

