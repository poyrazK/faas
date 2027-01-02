/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A tool your own code runs when the hosted agent calls it.
 */
export type HostedAgentCallerTool = {
  name: string;
  description: string;
  input_schema?: any;
  read_only?: boolean;
  trusted?: boolean;
  mode?: string;
  timeout_sec?: number;
};

