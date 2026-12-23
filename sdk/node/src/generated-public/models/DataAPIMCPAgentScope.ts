/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A stored agent scope.
 */
export type DataAPIMCPAgentScope = {
  name: string;
  connection_id: string;
  /**
   * Whether a live connection has this id.
   */
  connection_live: boolean;
  tables: Array<string>;
  functions: Array<string>;
  subject?: string;
  read_only?: boolean;
  created_at: string;
  updated_at: string;
};

