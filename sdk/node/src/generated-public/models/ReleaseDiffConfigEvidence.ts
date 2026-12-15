/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The evidence used for one side of the configuration comparison.
 */
export type ReleaseDiffConfigEvidence = {
  source: 'recorded_at_startup' | 'inferred_from_history' | 'unavailable';
  scope: string;
  observed_at?: string;
};

