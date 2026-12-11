/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The GitHub Actions trust of a keyless agent connection (ADR-20261211105719).
 */
export type AgentGitHubActionsTrustResponse = {
  connection_id: string;
  repository: string;
  repository_id: number;
  repository_owner_id: number;
  workflow_path: string;
  /**
   * refs/heads/<branch>.
   */
  ref: string;
  /**
   * The aud the workflow requests its OIDC token for.
   */
  audience: string;
  created_at: string;
  updated_at: string;
};

