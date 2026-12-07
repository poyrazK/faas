/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * GitHub job and response evidence reported for an exact production smoke attempt.
 */
export type GitHubProductionSmokeReport = {
  deployment_id: string;
  event_id: string;
  verification_attempt_id: string;
  github_deployment_id: string;
  status: 'running' | 'passed' | 'failed';
};

