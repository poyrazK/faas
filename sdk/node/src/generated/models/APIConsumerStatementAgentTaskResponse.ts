/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One completed paid handoff from another account's agent, charged at the skill's card price.
 */
export type APIConsumerStatementAgentTaskResponse = {
  handoff_id: string;
  skill: string;
  charged_at: string;
  amount_millicents: number;
};

