/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Outcome of inspecting a single planned restore source.
 */
export type ObjectSyncHeadResult = {
  key: string;
  /**
   * Requested public version ID when supplied.
   */
  version_id?: string;
  status: 'observed' | 'missing' | 'unverified';
  /**
   * Strong quoted ETag for an observed revision.
   */
  etag?: string;
  /**
   * Object size for an observed revision.
   */
  size_bytes?: number;
};

