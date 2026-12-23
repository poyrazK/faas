/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ObjectHTTPMetadata } from './ObjectHTTPMetadata.js';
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
  http_metadata?: ObjectHTTPMetadata;
  /**
   * Stored user metadata with lowercase keys. An empty map means the object has no user metadata. Omitted when unavailable.
   */
  user_metadata?: Record<string, string>;
  /**
   * Observed tag set. An empty map confirms no tags. Omitted when tags were not read.
   */
  tags?: Record<string, string>;
};

