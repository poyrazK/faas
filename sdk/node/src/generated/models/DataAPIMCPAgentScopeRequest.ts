/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One agent connection's scope on a Data API's MCP data tools. A bare name is in the API's first exposed schema and matches requests naming no schema; schema.name matches requests naming that schema.
 */
export type DataAPIMCPAgentScopeRequest = {
  /**
   * The agent's connection id from gregale mcp connection list.
   */
  connection_id: string;
  /**
   * Tables and views the agent may use.
   */
  tables?: Array<string>;
  /**
   * Functions the agent may call.
   */
  functions?: Array<string>;
  /**
   * JWT subject the agent acts as; absent for the API-wide one.
   */
  subject?: string;
  read_only?: boolean;
};

