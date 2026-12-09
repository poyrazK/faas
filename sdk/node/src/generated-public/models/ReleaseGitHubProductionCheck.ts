/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseGitHubWorkflowDelivery } from './ReleaseGitHubWorkflowDelivery.js';
/**
 * The GitHub check associated with verification of a production release.
 */
export type ReleaseGitHubProductionCheck = {
  status: string;
  message: string;
  url?: string;
  workflow_delivery?: ReleaseGitHubWorkflowDelivery;
};

