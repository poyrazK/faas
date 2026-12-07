/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A history purge of one key; the key's current value is unchanged.
 */
export type SecretHistoryPurgeResponse = {
  key: string;
  /**
   * Deployment scope of an app key; absent for a group key.
   */
  scope?: string;
  /**
   * Secret group of a group key; absent for an app key.
   */
  group?: string;
  /**
   * Number of retained earlier values destroyed.
   */
  purged: number;
};

