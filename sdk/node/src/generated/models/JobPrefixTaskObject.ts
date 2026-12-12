/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One object of a prefix run task, as listed.
 */
export type JobPrefixTaskObject = {
  ordinal: number;
  key: string;
  version_id?: string;
  size: number;
  etag?: string;
  last_modified?: string;
  /**
   * Presigned GET, when the run set presign.
   */
  url?: string;
  url_expires_at?: string;
};

