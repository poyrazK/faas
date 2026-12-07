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
  /**
   * The app's project environment when it also shares the key. Its
   * earlier values are retained apart and this purge does not reach
   * them; absent otherwise.
   *
   */
  project_environment?: string;
};

