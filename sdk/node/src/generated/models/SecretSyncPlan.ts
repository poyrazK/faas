/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A run's plan, key names only.
 */
export type SecretSyncPlan = {
  create: Array<string>;
  update: Array<string>;
  adopt: Array<string>;
  remove: Array<string>;
  skipped_existing: Array<string>;
  skipped_invalid: Array<string>;
  skipped_empty: Array<string>;
  duplicates: Array<string>;
  too_large: Array<string>;
  large_removal: boolean;
};

