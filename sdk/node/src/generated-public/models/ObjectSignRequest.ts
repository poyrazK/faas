/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ObjectDownloadPartResumeRange } from './ObjectDownloadPartResumeRange.js';
import type { ObjectDownloadResumeRange } from './ObjectDownloadResumeRange.js';
import type { ObjectEncryption } from './ObjectEncryption.js';
import type { ObjectWriteProtection } from './ObjectWriteProtection.js';
/**
 * Exact object operation to authorize at the branded S3 gateway. PUT binds one durable receipt and supports an explicit owned encryption selection.
 */
export type ObjectSignRequest = {
  method: 'GET' | 'HEAD' | 'PUT';
  key: string;
  /**
   * GET/HEAD only. Exact owned immutable public version UUID. Mutable null and native provider selectors are rejected. Omit for the current object.
   */
  version_id?: string;
  /**
   * GET only. One completed part of a multipart object. Use a strong quoted if_match ETag on owned storage or an immutable version_id on an enrolled versioned S3 backend. The whole-object resume_range field cannot be combined with part_number.
   */
  part_number?: number;
  /**
   * For GET, one strong quoted ETag pins the current object. Without checksum_mode or part_number, GET returns the stored bytes. For PUT, mutually exclusive with if_none_match. GCS accepts one strong quoted XML ETag or * and binds the observed content generation; a concurrent replacement is rejected even if it has the same ETag. Conditions are fixed in the signed capability.
   */
  if_match?: string;
  /**
   * PUT only. Create only if no live object exists. Mutually exclusive with if_match.
   */
  if_none_match?: '*';
  expires_in?: number;
  /**
   * Required for PUT; forbidden for GET.
   */
  size_bytes?: number;
  /**
   * Base64 SHA-256 of the entire body for an enrolled signed PUT. The returned request signs x-amz-checksum-sha256.
   */
  checksum_sha256?: string;
  /**
   * GET only. Requires either an exact If-Match ETag for the current object or a public version ID.
   */
  checksum_mode?: 'ENABLED';
  /**
   * Requires checksum_mode ENABLED and a backend with multipart verification. Return the part manifest when the object has composite SHA-256.
   */
  verify_multipart?: boolean;
  resume_range?: ObjectDownloadResumeRange;
  part_resume_range?: ObjectDownloadPartResumeRange;
  /**
   * PUT only.
   */
  content_type?: string;
  /**
   * Cache-Control value for PUT.
   */
  cache_control?: string;
  /**
   * Content-Disposition value for PUT.
   */
  content_disposition?: string;
  /**
   * Content-Encoding value for PUT.
   */
  content_encoding?: string;
  /**
   * Content-Language value for PUT.
   */
  content_language?: string;
  /**
   * PUT-only x-amz-meta-* values.
   */
  metadata?: Record<string, string>;
  /**
   * PUT-only S3 object tags.
   */
  tags?: Record<string, string>;
  protection?: ObjectWriteProtection;
  encryption?: ObjectEncryption;
};

