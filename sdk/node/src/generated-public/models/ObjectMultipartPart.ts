/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A part confirmed by the upstream object storage provider.
 */
export type ObjectMultipartPart = {
  part_number: number;
  etag: string;
  size_bytes: number;
  last_modified: string;
  /**
   * Provider-confirmed base64 SHA-256 of the part
   */
  checksum_sha256?: string;
};

