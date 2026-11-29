/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ObjectMultipartDownloadPart } from './ObjectMultipartDownloadPart.js';
/**
 * Ordered proof for one selected object revision with composite SHA-256.
 */
export type ObjectMultipartDownloadChecksum = {
  /**
   * Base64 composite SHA-256 with the part count suffix.
   */
  checksum_sha256: string;
  parts: Array<ObjectMultipartDownloadPart>;
};

