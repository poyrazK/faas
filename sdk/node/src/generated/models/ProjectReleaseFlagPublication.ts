/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseDiffFeatureFlags } from './ReleaseDiffFeatureFlags.js';
/**
 * Environment flag publication and its redacted comparison with the previous version.
 */
export type ProjectReleaseFlagPublication = {
  version: number;
  published_at: string;
  restored_from?: number;
  diff: ReleaseDiffFeatureFlags;
};

