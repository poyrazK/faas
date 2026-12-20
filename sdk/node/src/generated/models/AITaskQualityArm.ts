/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Quality and cost measured for one arm of a task study or rollout.
 */
export type AITaskQualityArm = {
  tasks: number;
  passed: number;
  /**
   * Quality passes per 100 assigned tasks.
   */
  pass_percent: number | null;
  /**
   * All measured AI spend divided by quality passes, in whole millicents.
   */
  millicents_per_pass: number | null;
};

