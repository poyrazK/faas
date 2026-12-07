/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { GitHubPushRunFailure } from './GitHubPushRunFailure.js';
/**
 * Details of the GitHub Actions run tied to the selected push.
 */
export type GitHubPushActionsRun = {
  id: string;
  attempt: string;
  status: string;
  /**
   * GitHub link for this exact workflow attempt.
   */
  url: string;
  workflow?: string;
  conclusion?: string;
  failure?: GitHubPushRunFailure;
};

