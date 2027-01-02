/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One reason to suspect a change.
 */
export type ReleaseCauseEvidence = {
  kind: 'error_line' | 'error_file' | 'route_file' | 'only_change';
  detail: string;
  file?: string;
  line?: number;
};

