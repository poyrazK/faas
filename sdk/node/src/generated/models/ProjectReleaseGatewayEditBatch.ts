/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseDiffRoutePolicy } from './ReleaseDiffRoutePolicy.js';
/**
 * One app's net gateway policy change in a committed transaction. Diff coverage reflects availability of the exact linked versions.
 */
export type ProjectReleaseGatewayEditBatch = {
  id: string;
  app_id: string;
  before_version?: number;
  after_version: number;
  diff: ReleaseDiffRoutePolicy;
};

