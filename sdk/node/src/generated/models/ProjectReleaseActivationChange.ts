/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseDiffActivationSide } from './ReleaseDiffActivationSide.js';
/**
 * An added, removed, or replaced workload release and the availability of its exact diff.
 */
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

