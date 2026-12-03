/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseDiffActivationSide } from './ReleaseDiffActivationSide.js';
export type ProjectReleaseActivationChange = {
  app_id: string;
  app_slug?: string;
  change: 'added' | 'changed' | 'removed';
  from?: ReleaseDiffActivationSide;
  to?: ReleaseDiffActivationSide;
  /**
   * The workload's target still has a deployment diff at this activation ID.
   */
  diff_available: boolean;
};

