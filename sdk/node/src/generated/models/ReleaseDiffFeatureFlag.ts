/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A recorded feature flag type, enabled state, kill switch, and Boolean default.
 */
export type ReleaseDiffFeatureFlag = {
  type: 'boolean' | 'variant';
  enabled: boolean;
  killed: boolean;
  boolean_default?: boolean;
};

