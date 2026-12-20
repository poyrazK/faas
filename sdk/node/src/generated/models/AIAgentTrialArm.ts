/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One arm of an agent trial with its target and progress.
 */
export type AIAgentTrialArm = {
  passed: number;
  failed: number;
  inconclusive: number;
  consistent_cases: number;
  charged_or_reserved_millicents: number;
  trials: any[] | null;
};

