/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ObjectEncryption } from './ObjectEncryption.js';
/**
 * Durable provider-neutral resumable upload session. The provider upload ID is private.
 */
export type ObjectMultipartUpload = {
  id: string;
  key: string;
  size_bytes: number;
  part_size_bytes: number;
  part_count: number;
  content_type: string;
  cache_control?: string;
  content_disposition?: string;
  content_encoding?: string;
  content_language?: string;
  /**
   * User metadata bound at initiation with lowercase keys.
   */
  metadata?: Record<string, string>;
  /**
   * Object tags bound at initiation.
   */
  tags?: Record<string, string>;
  /**
   * File fingerprint bound at session creation.
   */
  resume_fingerprint?: string;
  /**
   * Checksum algorithm bound when the upload was created.
   */
  checksum_algorithm?: string;
  /**
   * Provider-verified composite SHA-256 for a completed upload.
   */
  checksum_sha256?: string;
  /**
   * Exact destination ETag bound when the upload was created.
   */
  if_match?: string;
  /**
   * Create-only condition bound when the upload was created.
   */
  if_none_match?: '*';
  state: 'initiating' | 'active' | 'completing' | 'completing_conditional' | 'aborting' | 'completed' | 'aborted';
  /**
   * Persisted conditional completion rejection; retries retain the outcome.
   */
  completion_error_code?: string;
  /**
   * Actual committed ETag when completion is confirmed.
   */
  etag?: string;
  /**
   * Owned public version ID when completion is confirmed; null denotes a mutable provider version.
   */
  version_id?: string;
  encryption?: ObjectEncryption;
  expires_at: string;
  created_at: string;
};

