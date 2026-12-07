/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PutPostgresChangesRequest } from './PutPostgresChangesRequest.js';
/**
 * Information the CLI uses to finish a workload’s self-managed capture after rollout.
 */
export type ProjectPostgresChangesInstall = {
  /**
   * Name of the local environment variable containing the owner connection URL.
   */
  owner_env: string;
  request: PutPostgresChangesRequest;
};

