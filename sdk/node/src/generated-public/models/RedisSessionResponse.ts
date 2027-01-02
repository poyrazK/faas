/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AppTaskResponse } from './AppTaskResponse.js';
/**
 * An interactive connection to a cache and the one-time credential that attaches to it.
 */
export type RedisSessionResponse = {
  cache: string;
  app: string;
  environment?: string;
  read_only: boolean;
  address: string;
  task: AppTaskResponse;
};

