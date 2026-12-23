/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Provide exactly one GitHub source selector.
 */
export type FirstGitPreviewPlanRequest = {
  pull_request?: string;
  /**
   * Preview the default branch of a connected repository.
   */
  repository_url?: string;
  source_root?: string;
  check_path?: string;
  /**
   * Start command to pin after a plan was refused with start_command_required. It becomes the app's start command.
   */
  start_command?: string;
};

