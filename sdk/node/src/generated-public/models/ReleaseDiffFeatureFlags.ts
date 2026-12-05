/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseDiffFeatureFlagChange } from './ReleaseDiffFeatureFlagChange.js';
import type { ReleaseDiffFeatureFlagEvidence } from './ReleaseDiffFeatureFlagEvidence.js';
/**
 * Redacted changes to the published flag bundles pinned at first traffic for the selected deployments.
 */
export type ReleaseDiffFeatureFlags = {
  status: 'complete' | 'unavailable';
  baseline: ReleaseDiffFeatureFlagEvidence;
  target: ReleaseDiffFeatureFlagEvidence;
  changes: Array<ReleaseDiffFeatureFlagChange>;
  change_count: number;
  environment_settings_changed?: boolean;
  truncated?: boolean;
};

