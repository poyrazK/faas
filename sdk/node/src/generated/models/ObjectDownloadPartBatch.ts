/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ObjectDownloadSignedPart } from './ObjectDownloadSignedPart.js';
/**
 * Single-use download grants for an ordered prefix of the requested batch.
 */
export type ObjectDownloadPartBatch = {
  /**
   * The parts issued, in request order.
   */
  parts: Array<ObjectDownloadSignedPart>;
};

