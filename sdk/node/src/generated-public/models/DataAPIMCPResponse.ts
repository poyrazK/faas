/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The Data API's status and body for an MCP data tool operation.
 */
export type DataAPIMCPResponse = {
  app: string;
  /**
   * The Data API's HTTP status.
   */
  status: number;
  /**
   * The Data API's JSON answer; a non-JSON answer as a string.
   */
  body?: any;
  content_range?: string;
  duration_ms: number;
};

