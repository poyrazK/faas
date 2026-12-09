/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseGitHubProductionSmokeAttempt } from './ReleaseGitHubProductionSmokeAttempt.js';
/**
 * GitHub Actions smoke-check evidence for the promoted release.
 */
export type ReleaseGitHubProductionSmoke = {
  status: 'awaiting_run' | 'running' | 'passed' | 'failed';
  /**
   * Recent GitHub job attempts with the newest first.
   */
  attempts?: Array<ReleaseGitHubProductionSmokeAttempt>;
};

