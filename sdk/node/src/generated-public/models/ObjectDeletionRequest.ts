/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One durable mutation; reuse the ID for retries of the same key and selector.
 */
export type ObjectDeletionRequest = {
  id: string;
  key: string;
  /**
   * Omit for ordinary deletion; use null or an owned public version UUID for permanent deletion.
   */
  version_id?: string;
  /**
   * For marker creation on an enabled S3 bucket. Require this exact current public version or use absent to require that the key has no current version (no history or a latest delete marker). Omit version_id when using this precondition.
   */
  expected_current_version_id?: string;
};

