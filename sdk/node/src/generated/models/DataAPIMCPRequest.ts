/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One MCP data tool operation forwarded to the Data API.
 */
export type DataAPIMCPRequest = {
  operation: 'schema' | 'select' | 'rpc' | 'insert' | 'update' | 'write_rpc' | 'delete' | 'indexes';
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
   * JSON rows or values to write, or a write RPC's arguments; at most 256 KiB.
   */
  body?: any;
  upsert?: boolean;
};

