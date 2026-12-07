/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseGitHubProductionSmokeAttempt } from './ReleaseGitHubProductionSmokeAttempt.js';
export type ReleaseGitHubProductionSmoke = {
  status: 'awaiting_run' | 'running' | 'passed' | 'failed';
  /**
   * Recent GitHub job attempts with the newest first.
   */
  attempts?: Array<ReleaseGitHubProductionSmokeAttempt>;
};

