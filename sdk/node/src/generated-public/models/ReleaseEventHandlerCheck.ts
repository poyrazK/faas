/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseEventHandlerResult } from './ReleaseEventHandlerResult.js';
import type { ReleaseEventHandlerSubscriber } from './ReleaseEventHandlerSubscriber.js';
/**
 * Status and results of a contained handler check for a release candidate.
 */
export type ReleaseEventHandlerCheck = {
  deployment_id: string;
  subscriber?: ReleaseEventHandlerSubscriber;
  artifact_sha256?: string;
  fixtures_sha256: string;
  status: 'pending' | 'running' | 'passed' | 'failed' | 'timed_out';
  code?: string;
  started_at?: string;
  deadline_at?: string;
  finished_at?: string;
  fixtures: Array<ReleaseEventHandlerResult>;
};

