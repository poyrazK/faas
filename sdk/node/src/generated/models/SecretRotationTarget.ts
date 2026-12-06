/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * What a rotation policy covers; its fields are part of SetSecretRotationPolicyRequest and SecretRotationPolicy.
 */
export type SecretRotationTarget = {
  /**
   * Slug of the app the policy targets.
   */
  app?: string;
  /**
   * With app: deployment scope (default: default).
   */
  scope?: string;
  /**
   * Secret group name.
   */
  group?: string;
  /**
   * Slug of the project the policy targets.
   */
  project?: string;
  /**
   * With project: environment slug.
   */
  environment?: string;
  /**
   * The owner default, for every key without its own policy.
   */
  default?: boolean;
  /**
   * The key; absent for the owner default.
   */
  key?: string;
};

