/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PreviewBrowserJob } from './PreviewBrowserJob.js';
/**
 * Setup and GitHub job status for a preview environment browser check.
 */
export type PreviewBrowserSetup = {
  /**
   * Setup state, such as workflow_missing, queued, failed_before_report, or ready_to_require.
   */
  status: string;
  /**
   * Repository-relative path to the configured workflow.
   */
  workflow?: string;
  /**
   * How to continue setup from the current state.
   */
  next_action: string;
  /**
   * Command to require the current passing check for the project.
   */
  require_command?: string;
  github_job?: PreviewBrowserJob;
};

