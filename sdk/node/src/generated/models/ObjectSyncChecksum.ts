/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ObjectMultipartDownloadChecksum } from './ObjectMultipartDownloadChecksum.js';
/**
 * Checksum metadata for the selected object revision in a sync plan.
 */
export type ObjectSyncChecksum = {
  /**
   * Strong quoted ETag of the selected revision.
   */
  etag: string;
  /**
   * Owned immutable version ID when selected by the request.
   */
  version_id?: string;
  size_bytes: number;
  /**
   * Base64-encoded full-object SHA-256.
   */
  sha256?: string;
  multipart_checksum?: ObjectMultipartDownloadChecksum;
};

