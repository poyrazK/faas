/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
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

