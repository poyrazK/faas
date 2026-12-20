/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ObjectEncryption } from './ObjectEncryption.js';
import type { ObjectWriteProtection } from './ObjectWriteProtection.js';
/**
 * Final object identity, total size and optional owned encryption frozen at initiation for a resumable upload.
 */
export type CreateObjectMultipartUploadRequest = {
  key: string;
  size_bytes: number;
  content_type?: string;
  cache_control?: string;
  content_disposition?: string;
  content_encoding?: string;
  content_language?: string;
  /**
   * User metadata to store with the completed object. Supply keys without the x-amz-meta- prefix.
   */
  metadata?: Record<string, string>;
  /**
   * Object tags to store when the upload completes.
   */
  tags?: Record<string, string>;
  /**
   * Optional client file fingerprint. Retries must supply the same fingerprint to reuse an active upload.
   */
  resume_fingerprint?: string;
  /**
   * Require SHA-256 for every part on a supported bucket.
   */
  checksum_algorithm?: 'SHA256';
  /**
   * A single strong quoted ETag. The provider must match it at completion. Mutually exclusive with if_none_match.
   */
  if_match?: string;
  /**
   * The provider must find no current object at completion. Mutually exclusive with if_match.
   */
  if_none_match?: '*';
  protection?: ObjectWriteProtection;
  encryption?: ObjectEncryption;
};

