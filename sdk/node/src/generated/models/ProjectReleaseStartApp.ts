/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One app of a planned first release.
 */
export type ProjectReleaseStartApp = {
  app: string;
  /**
   * Deployment that serves production now.
   */
  deployment_id?: string;
  /**
   * Names of the variables copied to production.
   */
  variables: Array<string>;
  /**
   * Names of the secrets copied to production.
   */
  secrets: Array<string>;
  /**
   * Environment keys of the managed Postgres bindings that get their own production login on the same database. Data is not copied.
   */
  postgres_bindings?: Array<string>;
  /**
   * Variable prefixes of the bucket bindings that get their own production key on the same bucket. Objects are not copied.
   */
  bucket_bindings?: Array<string>;
  /**
   * Sources of the secret syncs that write the production secrets after the start.
   */
  secret_syncs?: Array<string>;
  /**
   * Names of the unused production variables the start replaces or removes.
   */
  replaced_variables?: Array<string>;
  /**
   * Names of the unused production secrets the start replaces or removes.
   */
  replaced_secrets?: Array<string>;
  /**
   * True when the copy must answer a request before traffic moves. Workers and internal services are not checked.
   */
  checked: boolean;
};

