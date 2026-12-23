/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ObjectSyncHeadResult } from './ObjectSyncHeadResult.js';
/**
 * Metadata results in the order of the restore preflight request.
 */
export type ObjectSyncHeadBatch = {
  entries: Array<ObjectSyncHeadResult>;
  /**
   * The API can return stored HTTP metadata for observed revisions.
   */
  http_metadata_supported?: boolean;
  /**
   * The API can return stored user metadata for observed revisions.
   */
  user_metadata_supported?: boolean;
  /**
   * The API can verify stored Content-Encoding and Content-Language for observed revisions.
   */
  encoding_and_language_supported?: boolean;
  /**
   * The backend can read tags for the selected revision.
   */
  tags_supported?: boolean;
};

