/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseDiffFeatureFlag } from './ReleaseDiffFeatureFlag.js';
import type { ReleaseDiffFlagRollout } from './ReleaseDiffFlagRollout.js';
/**
 * An observed change to one feature flag, including any changed rollout rules.
 */
export type ReleaseDiffFeatureFlagChange = {
  key: string;
  change: 'added' | 'removed' | 'changed';
  changed_fields?: Array<string>;
  before?: ReleaseDiffFeatureFlag;
  after?: ReleaseDiffFeatureFlag;
  rollouts?: Array<ReleaseDiffFlagRollout>;
};

