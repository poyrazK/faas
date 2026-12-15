/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PreviewRequestLookup } from './PreviewRequestLookup.js';
/**
 * Correlation data for an individual request captured by the preview gateway.
 */
export type PreviewRequestTrace = {
  request_id: string;
  trace_id: string;
  status: 'captured' | 'unavailable';
  lookup?: PreviewRequestLookup;
  /**
   * Signed-in dashboard link for the captured request.
   */
  evidence_url?: string;
};

