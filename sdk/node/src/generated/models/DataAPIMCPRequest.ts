/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One MCP data tool operation forwarded to the Data API.
 */
export type DataAPIMCPRequest = {
  operation: 'schema' | 'select' | 'rpc' | 'insert' | 'update' | 'write_rpc' | 'delete' | 'indexes' | 'sign_file';
  /**
   * Exposed schema (Accept-Profile); omit for the first.
   */
  schema?: string;
  relation?: string;
  function?: string;
  /**
   * PostgREST query string: select=, filters, order=, limit= (select defaults to 100, at most 1000).
   */
  query?: string;
  /**
   * JSON rows or values to write, or a write RPC's arguments; at most 256 KiB. For sign_file, the optional sign options {expires_in, download}, at most 4 KiB.
   */
  body?: any;
  upsert?: boolean;
  /**
   * sign_file: the storage bucket name, as in storage_objects.bucket.
   */
  bucket?: string;
  /**
   * sign_file: the stored file name, as in storage_objects.name.
   */
  file?: string;
};

