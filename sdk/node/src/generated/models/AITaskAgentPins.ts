/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Agent build pins that a rollout's canary split is held to.
 */
export type AITaskAgentPins = {
  account_id: string;
  app_id: string;
  deployment_id: string;
  build_id: string;
  commit_sha: string;
  prompt_id: string;
  prompt_version: number;
  control_route: string;
  control_revision_us: number;
  candidate_route: string;
  candidate_revision_us: number;
  task_type: string;
  success_rule: string;
};

