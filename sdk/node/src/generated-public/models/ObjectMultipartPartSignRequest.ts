/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Requested lifetime for one exact-length part capability.
 */
export type ObjectMultipartPartSignRequest = {
  expires_in?: number;
  /**
   * Base64 SHA-256 of the part. Required for SHA-256 sessions and signed into the returned request.
   */
  checksum_sha256?: string;
};

