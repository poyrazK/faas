/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PreviewFeedbackThread } from './PreviewFeedbackThread.js';
/**
 * Private, bounded review threads for the recorded PR preview. Requires app read scope.
 */
export type PreviewFeedback = {
  open_count: number;
  threads: Array<PreviewFeedbackThread>;
  more: boolean;
  /**
   * Signed-in dashboard link.
   */
  review_url?: string;
};

