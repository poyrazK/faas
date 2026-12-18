/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DataAPIMCPAgentScope } from './DataAPIMCPAgentScope.js';
/**
 * A Data API's agents mode and agent scopes.
 */
export type DataAPIMCPAgentsResponse = {
  app: string;
  mode: 'all' | 'only-listed';
  agents: Array<DataAPIMCPAgentScope>;
};

