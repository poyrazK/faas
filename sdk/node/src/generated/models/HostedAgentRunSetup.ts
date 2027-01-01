/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * What the `setup` command of the run's agent prepared for it. A queued run whose setup is `preparing` starts when it is ready. Only reading one run returns it, and only for an agent with a setup.
 */
export type HostedAgentRunSetup = {
  /**
   * `deleted`: the run used it, and it is not stored any more.
   */
  state: 'preparing' | 'ready' | 'failed' | 'deleted';
  /**
   * The end of a failed setup's output.
   */
  log_tail?: string;
  /**
   * Files of the repository that the command changed. The run has them as they are in its commit.
   */
  files_not_kept?: Array<string>;
};

