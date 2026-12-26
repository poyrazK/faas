/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Non-secret copy counts for an environment clone. Managed database or bucket data appears as shared only after explicit opt-in.
 */
export type ProjectEnvironmentCloneResponse = {
  configuration_copied: boolean;
  variables_copied: number;
  secrets_copied: number;
  /**
   * Destination-to-source references copied under the new catalog environment identity. Git source bindings, ownership, overrides and runtime receipts are not copied.
   */
  secret_references_copied?: number;
  /**
   * Secrets the source environment shares with every service, copied to the new environment. Values are never returned.
   */
  project_secrets_copied?: number;
  workloads_copied: number;
  bindings_copied: number;
  routes_copied: number;
  policies_copied: number;
  shared_resources: Array<'domains' | 'policies' | 'routes' | 'managed_postgres_data' | 'object_storage_bucket_data'>;
  /**
   * Redis cache URLs the copy brought along and then removed, as "APP KEY". A cache binding serves one environment, so the new environment gets a cache only when one is bound to it.
   */
  cache_variables_removed?: Array<string>;
  /**
   * What the source environment has and this clone did not copy. Create the ones the new environment needs.
   */
  not_copied?: Array<'crons' | 'event_subscriptions' | 'consumers' | 'alert_rules' | 'stored_workflows'>;
};

