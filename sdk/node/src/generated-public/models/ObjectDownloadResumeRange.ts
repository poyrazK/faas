/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Retry the remaining bytes of a verified multipart GET. Requires checksum_mode ENABLED and verify_multipart true. Use the same exact ETag or immutable version as the original request.
 */
export type ObjectDownloadResumeRange = {
  /**
   * Zero-based start of an original upload part.
   */
  offset: number;
  /**
   * Total size of the selected object in bytes.
   */
  size_bytes: number;
};

