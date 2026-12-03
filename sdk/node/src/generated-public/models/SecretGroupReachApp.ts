/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One app scope a secret group reaches.
 */
export type SecretGroupReachApp = {
  app: string;
  scope: string;
  /**
   * Booted instances that hold their environment.
   */
  instances: number;
  /**
   * Instances that booted before the latest value change.
   */
  stale_instances: number;
};

