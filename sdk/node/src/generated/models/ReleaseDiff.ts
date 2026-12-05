/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseDiffAPIContract } from './ReleaseDiffAPIContract.js';
import type { ReleaseDiffBaseline } from './ReleaseDiffBaseline.js';
import type { ReleaseDiffBindings } from './ReleaseDiffBindings.js';
import type { ReleaseDiffCode } from './ReleaseDiffCode.js';
import type { ReleaseDiffConfig } from './ReleaseDiffConfig.js';
import type { ReleaseDiffDatabase } from './ReleaseDiffDatabase.js';
import type { ReleaseDiffDependencies } from './ReleaseDiffDependencies.js';
import type { ReleaseDiffFeatureFlags } from './ReleaseDiffFeatureFlags.js';
import type { ReleaseDiffField } from './ReleaseDiffField.js';
import type { ReleaseDiffRetainedBaseline } from './ReleaseDiffRetainedBaseline.js';
import type { ReleaseDiffRoutePolicy } from './ReleaseDiffRoutePolicy.js';
import type { ReleaseDiffSide } from './ReleaseDiffSide.js';
/**
 * What changed between two releases of one app.
 */
export type ReleaseDiff = {
  app: string;
  from?: ReleaseDiffSide;
  to: ReleaseDiffSide;
  baseline?: ReleaseDiffBaseline;
  retained_baseline?: ReleaseDiffRetainedBaseline;
  /**
   * One line, such as "new code, 2 config keys, 5 packages".
   */
  summary: string;
  code: ReleaseDiffCode;
  config: ReleaseDiffConfig;
  dependencies: ReleaseDiffDependencies;
  runtime: Array<ReleaseDiffField>;
  database: ReleaseDiffDatabase;
  bindings?: ReleaseDiffBindings;
  api_contract?: ReleaseDiffAPIContract;
  route_policy?: ReleaseDiffRoutePolicy;
  feature_flags?: ReleaseDiffFeatureFlags;
};

