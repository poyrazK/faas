/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { GitHubReleaseCheckEvidence } from './GitHubReleaseCheckEvidence.js';
export type DeploymentCheckPolicyEvidence = {
  revision: number;
  current_revision: number;
  status: 'pending' | 'failed' | 'passed' | 'unavailable' | 'policy_changed';
  checks: Array<GitHubReleaseCheckEvidence>;
};

