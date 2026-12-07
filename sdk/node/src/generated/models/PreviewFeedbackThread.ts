/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PreviewFeedbackResolution } from './PreviewFeedbackResolution.js';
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

