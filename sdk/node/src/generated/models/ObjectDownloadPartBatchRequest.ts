/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ObjectDownloadPartProof } from './ObjectDownloadPartProof.js';
/**
 * Requests single-use URLs for a batch of parts from one verified plan.
 */
export type ObjectDownloadPartBatchRequest = {
  key: string;
  /**
   * Public immutable version ID used by the download plan.
   */
  version_id?: string;
  /**
   * Strong ETag from the plan for the current object. Omit when selecting a version ID.
   */
  if_match?: string;
  /**
   * Optional URL lifetime in seconds.
   */
  expires_in?: number;
  /**
   * Private token encoding 32 random bytes in unpadded base64url. Reuse only with the same request body.
   */
  recovery_token?: string;
  /**
   * Proofs for distinct part numbers in the order to issue them.
   */
  parts: Array<ObjectDownloadPartProof>;
};

