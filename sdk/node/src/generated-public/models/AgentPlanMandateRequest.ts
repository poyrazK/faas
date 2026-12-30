/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Lets an agent connection upgrade the plan without asking, up to max_plan.
 */
export type AgentPlanMandateRequest = {
  /**
   * The highest plan the agent may move the account to.
   */
  max_plan: 'hobby' | 'pro' | 'scale';
  /**
   * Days until the mandate ends.
   */
  expires_in_days?: number;
};

