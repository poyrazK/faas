/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Provider ETag returned after uploading one numbered part.
 */
export type ObjectMultipartCompletedPart = {
  part_number: number;
  etag: string;
  /**
   * Expected base64 SHA-256 of the part. Required for SHA-256 sessions.
   */
  checksum_sha256?: string;
};

