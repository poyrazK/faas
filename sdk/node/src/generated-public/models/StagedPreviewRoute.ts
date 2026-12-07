/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A saved preview comparison and its zero-traffic production candidate.
 */
export type StagedPreviewRoute = {
  status: 'pending' | 'passed' | 'failed' | 'unavailable';
  http_status?: number;
  checked_at: string;
};

