/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Turns MCP data tools on with a Data API server key, an optional JWT subject and read-only mode.
 */
export type DataAPIMCPSettingsRequest = {
  /**
   * The Data API server key whose SHA-256 is in the app's slot m.
   */
  key: string;
  subject?: string;
  read_only?: boolean;
};

