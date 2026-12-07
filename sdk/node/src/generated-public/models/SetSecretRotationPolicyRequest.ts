/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One rotation policy target (see SecretRotationTarget) and its interval.
 */
export type SetSecretRotationPolicyRequest = {
  app?: string;
  scope?: string;
  group?: string;
  project?: string;
  environment?: string;
  default?: boolean;
  key?: string;
  /**
   * Rotation interval in days.
   */
  every_days: number;
};

