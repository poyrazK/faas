/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * List recorded stages, select an exact stage ID, select the latest occurrence of a step, or use an empty object for the latest recorded stage.
 */
export type DebugCompareRolloutStageRequest = {
  list?: boolean;
  id?: string;
  /**
   * One-based rollout step.
   */
  step?: number;
};

