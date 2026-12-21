/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One declared configuration check with a non-secret remediation hint.
 */
export type SourceConfigurationCheck = {
  kind: string;
  key?: string;
  database?: string;
  access?: string;
  status: 'present' | 'missing' | 'not_ready' | 'unknown';
  next_action?: string;
};

