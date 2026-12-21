/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Change the app’s automatic promotion policy with its expected generation.
 */
export type SetReleaseAutomationRequest = {
  enabled: boolean;
  expected_generation: number;
  rollout?: 'direct' | 'balanced';
};

