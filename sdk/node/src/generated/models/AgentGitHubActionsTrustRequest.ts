/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The GitHub Actions workflow and branch whose runs may act as an agent key connection (ADR-20261211105719).
 */
export type AgentGitHubActionsTrustRequest = {
  /**
   * OWNER/NAME.
   */
  repository: string;
  /**
   * GitHub's immutable repository id.
   */
  repository_id: number;
  /**
   * GitHub's immutable id of the repository's owner.
   */
  repository_owner_id: number;
  /**
   * The workflow file. Default `.github/workflows/gregale-agent.yml`.
   */
  workflow_path?: string;
  /**
   * The branch the workflow runs on, without `refs/heads/`.
   */
  branch: string;
};

