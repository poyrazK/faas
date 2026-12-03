/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ObjectBucketRetry } from './ObjectBucketRetry.js';
/**
 * Logical bucket metadata without upstream credentials or placement details.
 */
export type ObjectBucket = {
  id: string;
  name: string;
  scope: string;
  region: string;
  state: 'provisioning' | 'ready' | 'deleting';
  public: boolean;
  serve_at?: string;
  created_at: string;
  retry?: ObjectBucketRetry;
  /**
   * Whether this bucket supports guarded management multipart uploads.
   */
  conditional_multipart?: boolean;
  /**
   * Whether this bucket supports SHA-256 checksums on managed multipart uploads.
   */
  multipart_checksum_sha256?: boolean;
  /**
   * Whether this bucket supports SHA-256 checksums on managed single-request uploads.
   */
  signed_put_checksum_sha256?: boolean;
  /**
   * Whether this bucket supports verified downloads with full-object SHA-256.
   */
  verified_download_sha256?: boolean;
  /**
   * Whether verified downloads also support composite SHA-256 from multipart uploads.
   */
  verified_multipart_download_sha256?: boolean;
  /**
   * Whether verified multipart downloads can request signed retries from a verified part boundary.
   */
  resumable_verified_downloads?: boolean;
};

