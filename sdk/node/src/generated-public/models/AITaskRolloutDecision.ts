/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Decision to promote, hold or stop a task rollout.
 */
export type AITaskRolloutDecision = {
  action: 'stop' | 'promote';
  revision: number;
};

