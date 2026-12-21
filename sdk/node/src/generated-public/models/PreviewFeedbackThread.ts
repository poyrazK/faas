/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PreviewFeedbackResolution } from './PreviewFeedbackResolution.js';
/**
 * A review comment tied to an exact preview deployment and page.
 */
export type PreviewFeedbackThread = {
  id: string;
  path: string;
  /**
   * Untrusted reviewer text.
   */
  note: string;
  commit_sha: string;
  deployment_id: string;
  created_at: string;
  resolution?: PreviewFeedbackResolution;
};

