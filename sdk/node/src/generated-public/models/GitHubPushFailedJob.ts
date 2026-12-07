/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The failed job and first failing step reported for a push workflow.
 */
export type GitHubPushFailedJob = {
  id: string;
  name: string;
  conclusion: string;
  /**
   * The first failed or timed-out step if GitHub reported one.
   */
  failed_step?: string;
  /**
   * GitHub link for this exact job.
   */
  url: string;
};

