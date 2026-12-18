/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Inclusive byte range for the unread suffix of one verified multipart part. Offsets are relative to the object. Requires part_number, the plan's part proof header, and the original ETag or immutable version. Omit checksum_mode.
 */
export type ObjectDownloadPartResumeRange = {
  /**
   * First unread byte strictly inside the original part.
   */
  start: number;
  /**
   * Last byte of the original part.
   */
  end: number;
};

