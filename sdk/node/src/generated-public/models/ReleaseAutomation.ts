/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * An app’s automatic promotion policy and its current progress.
 */
export type ReleaseAutomation = {
  mode: 'disabled' | 'enabled' | 'paused';
  generation: number;
  deployment_id?: string;
  phase?: string;
  blocker?: string;
  message?: string;
  rollout?: 'direct' | 'balanced';
  /**
   * One-based canary step
   */
  canary_step?: number;
  canary_total_steps?: number;
};

