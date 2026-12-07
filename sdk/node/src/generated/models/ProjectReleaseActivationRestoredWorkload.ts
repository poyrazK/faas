/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseDiffActivationSide } from './ReleaseDiffActivationSide.js';
/**
 * A workload and release restored by a project rollback activation.
 */
export type ProjectReleaseActivationRestoredWorkload = {
  app_id: string;
  app_slug?: string;
  release: ReleaseDiffActivationSide;
};

