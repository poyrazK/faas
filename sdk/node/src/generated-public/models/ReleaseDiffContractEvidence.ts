/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The origin and capture time of an API contract used in a release comparison.
 */
export type ReleaseDiffContractEvidence = {
  source: 'deployment_document' | 'deployment_snapshot' | 'unavailable';
  document_source?: 'cold_boot' | 'manual_upload';
  captured_at?: string;
};

