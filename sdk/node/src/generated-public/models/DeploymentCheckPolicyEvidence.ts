/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { GitHubReleaseCheckEvidence } from './GitHubReleaseCheckEvidence.js';
/**
 * The policy revision and check results recorded for a particular deployment.
 */
export type DeploymentCheckPolicyEvidence = {
  revision: number;
  current_revision: number;
  status: 'pending' | 'failed' | 'passed' | 'unavailable' | 'policy_changed';
  checks: Array<GitHubReleaseCheckEvidence>;
};

