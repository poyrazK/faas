/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Builder cache lookup result and optional dependency restore details for this build attempt.
 */
export type DeploymentBuildCache = {
  status: 'hit' | 'miss' | 'invalidated' | 'bypassed';
  /**
   * Observed lookup result or a verified input difference from the older live deployment in the same app and scope.
   */
  reason: 'exact_match' | 'clean_rebuild' | 'entry_missing' | 'source_changed' | 'recipe_changed' | 'builder_unavailable' | 'cache_unavailable' | 'lease_failed' | 'reuse_unavailable' | 'entry_invalid' | 'source_maps_invalid' | 'builder_changed' | 'origin_unverified';
  /**
   * True when the builder received a prior BuildKit cache. Individual steps can still miss. Omitted when no restore was attempted or reported.
   */
  dependencies_restored?: boolean;
  /**
   * Deployment compared for source_changed or recipe_changed. It need not have produced a cached image.
   */
  previous_deployment?: string;
};

