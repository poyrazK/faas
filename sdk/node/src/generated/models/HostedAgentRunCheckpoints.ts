/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The steps a run can be taken back to with `from_step`. Only reading one run returns it, and only when its agent version sets `checkpoints`.
 */
export type HostedAgentRunCheckpoints = {
  /**
   * Model calls, numbered from 1; 0 is the run's start.
   */
  steps: Array<number>;
  /**
   * Why the run took no more checkpoints before it ended.
   */
  stopped?: 'max_steps' | 'too_large' | 'timeout' | 'failed';
  /**
   * When the steps are deleted.
   */
  expires_at?: string;
};

