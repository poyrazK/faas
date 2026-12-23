/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * MCP data tools settings of a Data API app.
 */
export type DataAPIMCPSettingsResponse = {
  app: string;
  /**
   * The stage environment the settings belong to; absent for production.
   */
  environment?: string;
  enabled: boolean;
  /**
   * JWT subject MCP data tools act as; absent for none.
   */
  subject?: string;
  read_only?: boolean;
  updated_at?: string;
};

