/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The keyless CI run that made the request, from the GitHub Actions OIDC token it exchanged. Absent for requests made with the agent's key itself.
 */
export type AgentActivityRun = {
  /**
   * The run's repository, owner/name.
   */
  repository: string;
  /**
   * The workflow file and ref the run used.
   */
  workflow_ref: string;
  /**
   * The branch the run ran on.
   */
  ref: string;
  /**
   * The commit the run ran.
   */
  sha: string;
  /**
   * The GitHub Actions run ID.
   */
  run_id: number;
  /**
   * The run's attempt, from 1.
   */
  run_attempt: number;
  /**
   * The run attempt on GitHub.
   */
  url: string;
};

