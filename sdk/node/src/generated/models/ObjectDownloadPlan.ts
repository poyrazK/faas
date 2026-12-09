/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ObjectMultipartDownloadChecksum } from './ObjectMultipartDownloadChecksum.js';
/**
 * Verified multipart layout and expiring proofs for the selected object revision.
 */
export type ObjectDownloadPlan = {
  /**
   * Strong quoted ETag of the selected object revision.
   */
  etag: string;
  version_id?: string;
  size_bytes: number;
  manifest: ObjectMultipartDownloadChecksum;
  /**
   * Short-lived proofs in the same order as the verified manifest.
   */
  part_proofs: Array<string>;
  expires_at: string;
  /**
   * The batch signing endpoint accepts private recovery tokens.
   */
  batch_recovery?: boolean;
  /**
   * The signing endpoint supports single-use URLs for unread part suffixes.
   */
  part_range_retries?: boolean;
};

