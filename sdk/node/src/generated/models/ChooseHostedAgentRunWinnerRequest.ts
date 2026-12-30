/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type ChooseHostedAgentRunWinnerRequest = {
  /**
   * The candidate to choose.
   */
  run_id: string;
  /**
   * Also send its result to where the agent delivers. A comment or check is updated; an email, review or pull request is a new one.
   */
  deliver?: boolean;
};

