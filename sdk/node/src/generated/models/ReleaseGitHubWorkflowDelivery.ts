/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseGitHubProductionSmoke } from './ReleaseGitHubProductionSmoke.js';
/**
 * The saved delivery status for a release verification workflow.
 */
export type ReleaseGitHubWorkflowDelivery = {
  status: string;
  event_id: string;
  delivered_at?: string;
  smoke?: ReleaseGitHubProductionSmoke;
};

